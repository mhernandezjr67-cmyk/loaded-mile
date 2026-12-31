// Package alert tells a person when something needs them. One problem makes one
// alert, with a reminder while it lasts and a note when it is over. Alerts name
// the part and what happened. They never carry log lines, which could hold
// patient details.
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"loadedmile/ops/leaks"
)

// Level says how loud an alert is.
type Level string

const (
	Note     Level = "note"     // it fixed itself; recorded and sent once
	Warning  Level = "warning"  // look today
	Critical Level = "critical" // look now
	Over     Level = "over"     // the problem has ended
)

// Alert is one message.
type Alert struct {
	At     time.Time `json:"at"`
	Key    string    `json:"key"` // one per problem, such as part:core
	Level  Level     `json:"level"`
	Title  string    `json:"title"`
	Detail string    `json:"detail,omitempty"`
}

// Sender delivers alerts to a person.
type Sender interface {
	Send(context.Context, Alert) error
	Name() string
}

// Desk holds the open problems and sends the messages.
type Desk struct {
	Remind time.Duration // how often to repeat an open critical alert
	file   string
	send   []Sender

	mu     sync.Mutex
	open   map[string]*openItem
	recent []Alert
	failed string // the last delivery problem, for the status page
	queue  chan Alert
	done   chan struct{}
}

type openItem struct {
	Alert
	next time.Time
}

// New opens a desk that records to file and sends through each sender.
func New(file string, senders ...Sender) *Desk {
	d := &Desk{Remind: 30 * time.Minute, file: file, send: senders, open: map[string]*openItem{}, queue: make(chan Alert, 256), done: make(chan struct{})}
	if b, err := os.ReadFile(file); err == nil {
		for line := range strings.Lines(string(b)) {
			var a Alert
			if json.Unmarshal([]byte(line), &a) == nil {
				d.keep(a)
			}
		}
	}
	go d.deliver()
	return d
}

func (d *Desk) keep(a Alert) {
	d.recent = append(d.recent, a)
	if len(d.recent) > 200 {
		d.recent = d.recent[len(d.recent)-200:]
	}
}

// Raise reports a problem. The same problem again is silent unless it got worse
// or a reminder is due.
func (d *Desk) Raise(key string, level Level, title, detail string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if o := d.open[key]; o != nil {
		worse := level == Critical && o.Level == Warning
		if !worse && now.Before(o.next) {
			return
		}
	}
	a := Alert{At: now, Key: key, Level: level, Title: title, Detail: detail}
	d.open[key] = &openItem{a, now.Add(d.Remind)}
	d.post(a)
}

// Tell records something that is already over and sends it once.
func (d *Desk) Tell(key, title, detail string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.post(Alert{At: time.Now(), Key: key, Level: Note, Title: title, Detail: detail})
}

// Clear ends a problem, if it was open.
func (d *Desk) Clear(key, title string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open[key] == nil {
		return
	}
	delete(d.open, key)
	d.post(Alert{At: time.Now(), Key: key, Level: Over, Title: title})
}

func (d *Desk) post(a Alert) {
	a.Title, _ = leaks.Clean(a.Title)
	a.Detail, _ = leaks.Clean(a.Detail)
	d.keep(a)
	// The file can fail on a full disk. The message still goes out.
	if f, err := os.OpenFile(d.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		b, _ := json.Marshal(a)
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
	select {
	case d.queue <- a:
	default:
		d.failed = "too many alerts are waiting to be sent"
	}
}

func (d *Desk) deliver() {
	defer close(d.done)
	for a := range d.queue {
		for _, s := range d.send {
			err := errors.New("not tried")
			for try := 0; try < 4 && err != nil; try++ {
				if try > 0 {
					time.Sleep(time.Duration(1<<try) * 250 * time.Millisecond)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err = s.Send(ctx, a)
				cancel()
			}
			d.mu.Lock()
			if err != nil {
				d.failed = fmt.Sprintf("%s could not deliver an alert at %s", s.Name(), time.Now().Format("15:04"))
			} else {
				d.failed = ""
			}
			d.mu.Unlock()
		}
	}
}

// Close sends what is waiting and stops.
func (d *Desk) Close() {
	close(d.queue)
	select {
	case <-d.done:
	case <-time.After(10 * time.Second):
	}
}

// Open lists problems that have not ended.
func (d *Desk) Open() []Alert {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Alert
	for _, o := range d.open {
		out = append(out, o.Alert)
	}
	return out
}

// IsOpen says whether a problem has been raised and has not ended.
func (d *Desk) IsOpen(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open[key] != nil
}

// Recent lists the newest alerts first.
func (d *Desk) Recent(n int) []Alert {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Alert
	for i := len(d.recent) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, d.recent[i])
	}
	return out
}

// Trouble says whether alerts are failing to reach anyone.
func (d *Desk) Trouble() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failed
}

// Senders names where alerts go.
func (d *Desk) Senders() []string {
	var out []string
	for _, s := range d.send {
		out = append(out, s.Name())
	}
	return out
}

// Webhook posts alerts as JSON. The text field is what chat and paging services read.
type Webhook struct{ URL string }

// Name hides the address, because it usually contains a key.
func (Webhook) Name() string { return "webhook" }

// Ping asks for an address and says nothing else. Errors never show the
// address, because it usually contains a key.
func Ping(ctx context.Context, addr string) error {
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return errors.New("the address is not valid")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			return u.Err
		}
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("it answered %d", resp.StatusCode)
	}
	return nil
}

// Send posts one alert.
func (w Webhook) Send(ctx context.Context, a Alert) error {
	b, err := json.Marshal(struct {
		Text string `json:"text"`
		Alert
	}{Text(a), a})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(b))
	if err != nil {
		return errors.New("the webhook address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			return u.Err // without the address
		}
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("answered %d", resp.StatusCode)
	}
	return nil
}

// Email sends alerts by mail. The mail server must offer encryption unless it is on this computer.
type Email struct{ Host, User, Password, From, To string }

// Name says where alerts go.
func (Email) Name() string { return "email" }

// Send mails one alert.
func (e Email) Send(_ context.Context, a Alert) error {
	host, _, err := net.SplitHostPort(e.Host)
	if err != nil {
		return err
	}
	var auth smtp.Auth
	if e.User != "" {
		auth = smtp.PlainAuth("", e.User, e.Password, host) // refuses to send a password without encryption
	}
	line := func(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", line(e.From), line(e.To), line("Loaded Mile "+string(a.Level)+": "+a.Title), Text(a))
	return smtp.SendMail(e.Host, auth, e.From, strings.Split(e.To, ","), []byte(msg))
}

// Text is an alert in one line.
func Text(a Alert) string {
	s := strings.ToUpper(string(a.Level)) + ": " + a.Title
	if a.Detail != "" {
		s += ". " + a.Detail
	}
	return s + " (" + a.At.Format("Jan 2 15:04:05 MST") + ")"
}
