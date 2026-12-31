// Access is the one sign-in for all of Loaded Mile, and the gate every other part
// stands behind. It keeps the log of who looked at which patient record.
//
//	access serve       the sign-in and the gate, with the database in DATABASE_URL
//	access migrate     build or update the tables
//	access first-owner the first person who can add others
//	access service-key a key for another part
//	access check-log   read the whole log again and compare it with the seals
//	access letters     the newest letters. Nothing is really sent
//	access health      ask a running copy how it is
//	access take-doors  only in the source code: put the gate.json of every part into gate/parts.json
//
// There is no live mode. No letter leaves this computer.
package main

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the hours of the night, on a computer without its own list

	"loadedmile/access/door"
	"loadedmile/access/gate"
	"loadedmile/access/hub"
	"loadedmile/access/pass"
)

//go:embed web
var web embed.FS

// inRow is how many ports the ops folder keeps free for us, as ops.json asks. A part after
// those gets its fixed port only when -site promises people an address for it, and any
// free port if not. readme_test.go holds the two against each other.
const inRow = 120

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{"serve"}
	}
	f := map[string]func(context.Context, []string) error{"serve": serve, "migrate": migrate, "first-owner": firstOwner, "service-key": serviceKey, "check-log": checkLog, "letters": letters, "health": health, "take-doors": takeDoors}[args[0]]
	if f == nil {
		fmt.Fprintln(os.Stderr, "Use one of: serve, migrate, first-owner, service-key, check-log, letters, health. Add -h for the choices of each.")
		os.Exit(2)
	}
	if err := f(ctx, args[1:]); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func dsn() (string, error) {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v, nil
	}
	return "", errors.New("set DATABASE_URL to a PostgreSQL database")
}

func dataFlag(f *flag.FlagSet) *string {
	def := os.Getenv("DATA_DIR")
	if def == "" {
		def = "data"
	}
	return f.String("data", def, "folder for the keys and the copies of the seals. Back it up apart from the database")
}

func open(ctx context.Context, data string) (*door.Door, error) {
	at, err := dsn()
	if err != nil {
		return nil, err
	}
	return door.Open(ctx, at, data)
}

func migrate(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("migrate", flag.ContinueOnError)
	if err := f.Parse(args); err != nil {
		return err
	}
	at, err := dsn()
	if err != nil {
		return err
	}
	if err := door.Migrate(ctx, at); err != nil {
		return err
	}
	fmt.Println("The tables are up to date.")
	return nil
}

// pairs reads settings such as -part dispatch=http://127.0.0.1:8090.
type pairs map[string]string

func (p pairs) String() string { return "" }
func (p pairs) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	if !ok || k == "" || v == "" {
		return errors.New("write it as name=address")
	}
	p[k] = strings.TrimSuffix(v, "/")
	return nil
}

// where finds the parts: what was typed, then the settings the ops folder gives.
func where(row []string, typed pairs, getenv func(string) string) map[string]string {
	out := map[string]string{}
	for _, id := range row {
		if v := getenv(strings.ToUpper(id) + "_URL"); v != "" {
			out[id] = strings.TrimSuffix(v, "/")
		}
	}
	// The joined program runs its own copies on the next four ports. Those hold the
	// real work, so they win over a part that runs by itself.
	if u, err := url.Parse(out["app"]); err == nil && u.Port() != "" {
		n, _ := strconv.Atoi(u.Port())
		for id, more := range map[string]int{"patients": 1, "dispatch": 3, "workspace": 4} {
			out[id] = u.Scheme + "://" + net.JoinHostPort(u.Hostname(), strconv.Itoa(n+more))
		}
		// Its billing engine is inside it and has no pages of its own. One that runs by itself is empty.
		delete(out, "core")
	}
	for id, v := range typed {
		out[id] = v
	}
	return out
}

// takeDoors reads what the other folders of the source code say about their doors.
func takeDoors(_ context.Context, args []string) error {
	root := ".."
	if len(args) > 0 {
		root = args[0]
	}
	changed, err := gate.TakeIn(".", root, inRow)
	fmt.Println("Taken in:", cmp.Or(strings.Join(changed, ", "), "nothing new"))
	return err
}

// beside is the folder that holds all parts, when the program runs in its own folder of the source code, as ops starts it.
func beside() string {
	if _, err := os.Stat(filepath.Join("gate", "parts.json")); err != nil {
		return ""
	}
	return ".."
}

func serve(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	def := os.Getenv("ADDR")
	if def == "" {
		def = "127.0.0.1:8300"
	}
	addr := f.String("addr", def, "address of the sign-in. The parts use the ports after it")
	data := dataFlag(f)
	parts, sites := pairs{}, pairs{}
	f.Var(parts, "part", "where a part listens, such as dispatch=http://127.0.0.1:8090. Repeat it for each part")
	f.Var(sites, "site", "the address people use, such as dispatch=https://dispatch.example.com, or hub=... Repeat it")
	behind := f.String("behind", "", "addresses of the web server in front, separated by commas. Only those are believed about where a browser is")
	sample := f.Bool("sample", false, "made-up agencies and people, and a page with their codes. Never with real ones")
	folder := f.String("doors", beside(), "the folder that holds all parts, each with its door in gate.json. Empty: only gate/parts.json")
	if err := f.Parse(args); err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(*addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr has to be on this computer. Put a web server with HTTPS in front, and name it with -behind and -site")
	}
	first, err := strconv.Atoi(port)
	if err != nil {
		return err
	}
	all, changed, wrong := gate.Now(*folder, inRow)
	if all == nil {
		return wrong
	}
	if wrong != nil {
		slog.Error("a part describes its door in a way that cannot be used. Its door stays as it was", "error", wrong)
	}
	if len(changed) > 0 {
		slog.Info("doors that differ from gate/parts.json were taken from the parts themselves", "parts", changed)
	}
	row := gate.Row(all)
	to := where(row, parts, os.Getenv)
	for _, m := range []map[string]string{to, sites} {
		for id := range m {
			if all[id] == nil && id != "hub" {
				return fmt.Errorf("there is no part called %q in gate/parts.json", id)
			}
		}
	}
	at, err := dsn()
	if err != nil {
		return err
	}
	// The database may start after us, or be away for a moment.
	var d *door.Door
	for wait := time.Second; ; wait = min(2*wait, 15*time.Second) {
		if err = door.Migrate(ctx, at); err == nil {
			if d, err = door.Open(ctx, at, *data); err == nil {
				break
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.Warn("waiting for the database", "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	defer d.Close()
	public, err := pass.ReadKeys(filepath.Join(*data, "keys", "public.txt"))
	if err != nil {
		return err
	}
	keys, err := partKeys(filepath.Join(*data, "keys", "parts.json"))
	if err != nil {
		return err
	}
	from := address(strings.Split(*behind, ","))

	site := func(id string, port int) (string, bool, error) {
		s := sites[id]
		if s == "" {
			s = "http://" + net.JoinHostPort(host, strconv.Itoa(port))
		}
		u, err := url.Parse(s)
		if err != nil || u.Host == "" || u.Path != "" {
			return "", false, fmt.Errorf("the site of %s has to look like https://name.example.com", id)
		}
		if ip := net.ParseIP(u.Hostname()); u.Scheme != "https" && u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", false, fmt.Errorf("the site of %s has to be on https", id)
		}
		return s, u.Scheme == "https", nil
	}
	h := &hub.Hub{Door: d, Sample: *sample, From: from, Public: public}
	if h.Site, h.Secure, err = site("hub", first); err != nil {
		return err
	}
	d.Hub = h.Site
	if h.Web, err = fs.Sub(web, "web"); err != nil {
		return err
	}
	servers := []*http.Server{}
	lines := []net.Listener{}
	listen := func(port int) (net.Listener, error) {
		l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			lines = append(lines, l)
		}
		return l, err
	}
	defer func() {
		for _, l := range lines {
			l.Close()
		}
	}()
	add := func(h http.Handler) {
		servers = append(servers, &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10})
	}
	if _, err := listen(first); err != nil {
		return err
	}
	add(nil)
	doors := gate.Doors{} // filled before anyone is let in
	for i, id := range row {
		if to[id] == "" {
			continue
		}
		u, err := url.Parse(to[id])
		if err != nil || u.Host == "" {
			return fmt.Errorf("the address of %s is not one", id)
		}
		port := first + 1 + i
		if port >= first+inRow && sites[id] == "" {
			port = 0
		}
		l, err := listen(port)
		if err != nil && sites[id] == "" { // the port is taken, and nobody was promised it
			l, err = listen(0)
		}
		if err != nil {
			return err
		}
		g := &gate.Gate{Part: all[id], Door: d, To: u, Hub: h.Site, From: from, Key: keys}
		if g.Site, g.Secure, err = site(id, l.Addr().(*net.TCPAddr).Port); err != nil {
			return err
		}
		if g, err = gate.New(g); err != nil {
			return err
		}
		g.Doors = doors
		doors.Add(u, g.Site)
		h.Gates = append(h.Gates, g)
		add(g)
		slog.Info("a part is behind the gate", "part", id, "at", to[id], "open", g.Site)
	}
	if servers[0].Handler, err = h.Handler(); err != nil {
		return err
	}
	if *sample {
		if err := makeSample(ctx, d, *data); err != nil {
			return err
		}
	}
	go d.Mind(ctx, 10*time.Second, func(what string, err error) { slog.Error(what, "error", err) })
	for i, s := range servers {
		go func() {
			if err := s.Serve(lines[i]); !errors.Is(err, http.ErrServerClosed) {
				slog.Error("a page stopped", "error", err)
			}
		}()
	}
	slog.Info("open this in a browser", "address", h.Site)
	<-ctx.Done()
	late, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		s.Shutdown(late) //nolint:errcheck // the program is ending
	}
	return nil
}

// address finds where a browser is. What a browser says about itself is believed only
// when it comes through the web server named with -behind.
func address(behind []string) func(*http.Request) string {
	return func(r *http.Request) string {
		at, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			at = r.RemoteAddr
		}
		if at != "" && slices.Contains(behind, at) {
			f := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			for _, x := range slices.Backward(f) {
				ip := net.ParseIP(strings.TrimSpace(x))
				if ip == nil {
					break
				}
				at = ip.String()
				if !slices.Contains(behind, at) {
					break
				}
			}
		}
		return at
	}
}

// partKeys reads each person's own key for a part that wants one:
// {"app": {"BAY": {"msalinas": "key"}}}.
func partKeys(file string) (func(part, agency, person string) string, error) {
	all := map[string]map[string]map[string]string{}
	b, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return func(part, agency, person string) string { return all[part][agency][person] }, nil
}

func firstOwner(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("first-owner", flag.ContinueOnError)
	data, site := dataFlag(f), f.String("site", "http://127.0.0.1:8300", "address of the sign-in, for the link")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 3 {
		return errors.New(`write: access first-owner USER_ID EMAIL "NAME"`)
	}
	d, err := open(ctx, *data)
	if err != nil {
		return err
	}
	defer d.Close()
	d.Hub = strings.TrimSuffix(*site, "/")
	if err := d.FirstOwner(ctx, f.Arg(0), f.Arg(1), f.Arg(2)); err != nil {
		return err
	}
	return show(ctx, d, f.Arg(1), 1)
}

func serviceKey(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("service-key", flag.ContinueOnError)
	data := dataFlag(f)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return errors.New("name the part, such as dispatch")
	}
	d, err := open(ctx, *data)
	if err != nil {
		return err
	}
	defer d.Close()
	key, err := d.AddService(ctx, f.Arg(0))
	if err != nil {
		return err
	}
	fmt.Println(key)
	fmt.Fprintln(os.Stderr, "This is the only time it is shown. An older key for this part stopped working.")
	return nil
}

func checkLog(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("check-log", flag.ContinueOnError)
	data := dataFlag(f)
	keyFile := f.String("keys", "", "public.txt from a safe copy, instead of the one in the data folder")
	if err := f.Parse(args); err != nil {
		return err
	}
	d, err := open(ctx, *data)
	if err != nil {
		return err
	}
	defer d.Close()
	if *keyFile == "" {
		*keyFile = filepath.Join(*data, "keys", "public.txt")
	}
	keys, err := pass.ReadKeys(*keyFile)
	if err != nil {
		return err
	}
	v, err := d.Verify(ctx, keys, append([]string{d.SealFile()}, f.Args()...)...)
	if err != nil {
		return err
	}
	json.NewEncoder(os.Stdout).Encode(v) //nolint:errcheck // a closed terminal
	return nil
}

func show(ctx context.Context, d *door.Door, email string, n int) error {
	l, err := d.Letters(ctx, email, n)
	if err != nil {
		return err
	}
	for _, x := range l {
		fmt.Printf("To: %s\nSubject: %s\n\n%s\n\n", x.Email, x.Subject, x.Body)
	}
	return nil
}

func letters(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("letters", flag.ContinueOnError)
	data, n := dataFlag(f), f.Int("n", 5, "how many")
	if err := f.Parse(args); err != nil {
		return err
	}
	d, err := open(ctx, *data)
	if err != nil {
		return err
	}
	defer d.Close()
	return show(ctx, d, f.Arg(0), *n)
}

func health(_ context.Context, args []string) error {
	f := flag.NewFlagSet("health", flag.ContinueOnError)
	addr := f.String("addr", "127.0.0.1:8300", "address of the sign-in")
	if err := f.Parse(args); err != nil {
		return err
	}
	c := http.Client{Timeout: 3 * time.Second}
	r, err := c.Get("http://" + *addr + "/healthz")
	if err != nil {
		return err
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("it answered %s", r.Status)
	}
	fmt.Println("ok")
	return nil
}

func makeSample(ctx context.Context, d *door.Door, data string) error {
	file := filepath.Join(data, "sample-password.txt")
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		b = []byte("sample-" + strings.ToLower(door.Token()[:12]))
		err = os.WriteFile(file, b, 0o600)
	}
	if err != nil {
		return err
	}
	var s struct {
		Agencies []door.Agency `json:"agencies"`
		People   []door.Person `json:"people"`
	}
	raw, err := web.ReadFile("web/sample.json")
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err == nil {
		err = d.Sample(ctx, string(b), s.Agencies, s.People)
	}
	if err != nil {
		return err
	}
	fmt.Printf("\nMade-up people. The password of all of them: %s\nTheir codes are on %s/letters\n\n", b, d.Hub)
	return nil
}
