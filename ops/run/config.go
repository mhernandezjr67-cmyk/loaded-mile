// Package run keeps the billing software running: it starts every part,
// restarts what fails, backs up, updates safely and tells a person when needed.
package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"loadedmile/ops/alert"
	"loadedmile/ops/backup"
	"loadedmile/ops/proc"
)

// Config is everything that can be changed. Default fills in the rest.
type Config struct {
	Repo     string // the Git repository updates come from
	Root     string // the folder whose sub-folders are the parts
	Settings string // parts.json
	Dir      string // where everything this program makes is kept
	Page     string // address of the status page
	AdminDB  string // an existing PostgreSQL; empty means run a private one
	PG       string // folder of the PostgreSQL programs

	PublicKey string // locks backups
	KeyFile   string // opens them; only needed where restores are tested
	Backups   string
	Second    string // another place for the same backups, best on another machine; empty means none
	Keep      backup.Keep

	Limit   int64 // most disk to use
	Memory  int64 // most memory one part may hold; 0 means no limit
	Reserve int64 // held back for emergencies

	Senders []alert.Sender
	Testing bool   // shown on the page
	Local   bool   // started with the up command, for trying things out
	SignIn  bool   // the parts let in only people who came through the access part
	Domain  string // the parts' pages are at names under it, such as work.example.com, behind a web server with HTTPS
	Alive   string // address that is asked for every minute, so an outside service notices when this program dies

	Poll        time.Duration // between health checks
	StartMax    time.Duration // longest a part may take to start
	DownAfter   time.Duration // when a part that is not back becomes a critical alert
	Slow        time.Duration // retry gap for a part that keeps failing
	Trial       time.Duration // how long an update runs on the copy
	Watch       time.Duration // how long an update is watched for real
	BackupEvery time.Duration // 0 turns it off
	TestEvery   time.Duration // restore tests; 0 turns them off
	Say         func(string)  // plain progress for the person at the keyboard
}

// Default is a safe setup for a computer at a desk.
func Default(repo string) Config {
	dir := filepath.Join(repo, "ops", ".run")
	return Config{
		Repo: repo, Root: repo, Settings: filepath.Join(repo, "ops", "parts.json"), Dir: dir, Page: "127.0.0.1:7070",
		KeyFile: filepath.Join(dir, "keys", "backup.key"), Backups: filepath.Join(dir, "backups"), Keep: backup.DefaultKeep,
		Memory: proc.AllMemory() / 2, Limit: 10 << 30, Reserve: 256 << 20, Testing: true,
		Poll: 2 * time.Second, StartMax: 60 * time.Second, DownAfter: 30 * time.Second, Slow: time.Minute, Trial: 5 * time.Second, Watch: 20 * time.Second,
		BackupEvery: 6 * time.Hour, TestEvery: 24 * time.Hour, Say: func(string) {},
	}
}

// FromEnv applies LM_ settings.
func (c *Config) FromEnv() error {
	str := func(name string, to *string) {
		if v := os.Getenv(name); v != "" {
			*to = v
		}
	}
	str("LM_DIR", &c.Dir)
	if os.Getenv("LM_DIR") != "" {
		c.KeyFile, c.Backups = filepath.Join(c.Dir, "keys", "backup.key"), filepath.Join(c.Dir, "backups")
	}
	str("LM_PAGE", &c.Page)
	str("LM_DATABASE_ADMIN_URL", &c.AdminDB)
	str("LM_BACKUP_DIR", &c.Backups)
	str("LM_BACKUP_COPY_DIR", &c.Second)
	if f := os.Getenv("LM_BACKUP_PUBLIC_KEY_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("the backup public key could not be read: %w", err)
		}
		c.PublicKey = strings.TrimSpace(string(b))
	}
	str("LM_BACKUP_KEY_FILE", &c.KeyFile)
	var errs []error
	for _, d := range []struct {
		name string
		to   *time.Duration
	}{{"LM_BACKUP_EVERY", &c.BackupEvery}, {"LM_RESTORE_TEST_EVERY", &c.TestEvery}, {"LM_UPDATE_WATCH", &c.Watch}, {"LM_UPDATE_TRIAL", &c.Trial}, {"LM_START_MAX", &c.StartMax}} {
		if v := os.Getenv(d.name); v != "" {
			t, err := time.ParseDuration(v)
			if err != nil || t < 0 {
				errs = append(errs, fmt.Errorf("%s should look like 30s, 15m or 6h", d.name))
				continue
			}
			*d.to = t
		}
	}
	if v := os.Getenv("LM_DISK_LIMIT_GB"); v != "" {
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || n < 1 {
			errs = append(errs, errors.New("LM_DISK_LIMIT_GB should be a number of 1 or more"))
		} else {
			c.Limit = int64(n * (1 << 30))
		}
	}
	if v := os.Getenv("LM_PART_MEMORY_MB"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 || n > 0 && n < 64 {
			errs = append(errs, errors.New("LM_PART_MEMORY_MB should be 0 for no limit, or a whole number of 64 or more"))
		} else {
			c.Memory = n << 20
		}
	}
	if v := os.Getenv("LM_SITE"); v != "" {
		if !domain.MatchString(v) {
			errs = append(errs, errors.New("LM_SITE should be a name such as example.com, without https"))
		}
		c.Domain = v
	}
	switch v := os.Getenv("LM_SIGNIN"); v {
	case "":
	case "on", "off":
		c.SignIn = v == "on"
	default:
		errs = append(errs, errors.New("LM_SIGNIN should be on or off"))
	}
	// Nothing is sent to anyone unless this is switched on.
	if os.Getenv("LM_ALERTS") == "send" {
		c.Testing = false
		if u := os.Getenv("LM_ALERT_WEBHOOK"); u != "" {
			if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://127.0.0.1") {
				errs = append(errs, errors.New("LM_ALERT_WEBHOOK must start with https://"))
			}
			c.Senders = append(c.Senders, alert.Webhook{URL: u})
		}
		if to := os.Getenv("LM_ALERT_EMAIL_TO"); to != "" {
			c.Senders = append(c.Senders, alert.Email{Host: os.Getenv("LM_SMTP_HOST"), User: os.Getenv("LM_SMTP_USER"), Password: os.Getenv("LM_SMTP_PASSWORD"), From: os.Getenv("LM_ALERT_EMAIL_FROM"), To: to})
		}
		if u := os.Getenv("LM_ALIVE_URL"); u != "" {
			if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://127.0.0.1") {
				errs = append(errs, errors.New("LM_ALIVE_URL must start with https://"))
			}
			c.Alive = u
		}
		if len(c.Senders) == 0 {
			errs = append(errs, errors.New("LM_ALERTS=send needs LM_ALERT_WEBHOOK or LM_ALERT_EMAIL_TO, or nobody would hear about a problem"))
		}
	}
	if c.Second != "" && inside(c.Second, c.Dir) {
		errs = append(errs, errors.New("LM_BACKUP_COPY_DIR is inside LM_DIR. Use another disk, or better another machine"))
	}
	return errors.Join(errs...)
}

var domain = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z0-9-]{2,}$|^localhost$`)

func inside(path, dir string) bool {
	a, err1 := filepath.Abs(path)
	b, err2 := filepath.Abs(dir)
	rel, err3 := filepath.Rel(b, a)
	return errors.Join(err1, err2, err3) == nil && (rel == "." || filepath.IsLocal(rel))
}
