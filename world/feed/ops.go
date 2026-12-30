package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// opsScore is what the ops part says about the whole repository.
type opsScore struct {
	Parts    []string          `json:"parts_found"`
	Problems map[string]string `json:"parts_with_a_problem"`
	Scan     string            `json:"scan_for_secrets_and_patient_details"`
	ScanOK   bool              `json:"scan_passed"`
	Working  []string          `json:"services_that_came_up"`
	Backup   string            `json:"backup"`
	Restore  string            `json:"restore_test"`
	UpOK     bool              `json:"start_check_backup_restore_stop_passed"`
}

var serviceUp = regexp.MustCompile(`^\s+(\S+)\s+working\s+http`)

// watch has the ops part find, scan, start, back up, restore and stop everything.
func watch(ctx context.Context, repo, work string) (*opsScore, error) {
	r := &opsScore{Parts: []string{}, Problems: map[string]string{}, Working: []string{}}
	bin := filepath.Join(work, "ops")
	dir := filepath.Join(repo, "ops")
	if out, err := command(dir, nil, "go", "build", "-o", bin, "."); err != nil {
		return nil, fmt.Errorf("the ops part does not build: %s", lastLines(out, 3))
	}
	out, err := command(dir, nil, bin, "parts", "--json")
	if err != nil {
		return nil, fmt.Errorf("ops parts: %s", lastLines(out, 3))
	}
	var parts []struct{ Name, Problem string }
	if err := json.Unmarshal([]byte(out[strings.Index(out, "["):]), &parts); err != nil {
		return nil, fmt.Errorf("ops parts: %w", err)
	}
	for _, p := range parts {
		r.Parts = append(r.Parts, p.Name)
		if p.Problem != "" {
			r.Problems[p.Name] = p.Problem
		}
	}
	out, err = command(dir, nil, bin, "scan")
	r.Scan, r.ScanOK = lastLines(out, 1), err == nil

	home := filepath.Join(work, "ops-run")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, err
	}
	page, err := spare()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	out, err = commandContext(ctx, dir, []string{"LM_DIR=" + home, "LM_PAGE=127.0.0.1:" + strconv.Itoa(page)}, bin, "up", "--once")
	r.UpOK = err == nil
	for _, l := range strings.Split(out, "\n") {
		switch m := serviceUp.FindStringSubmatch(l); {
		case m != nil:
			r.Working = append(r.Working, m[1])
		case strings.Contains(l, "Backed up"):
			r.Backup = l[strings.Index(l, "Backed up"):]
		case strings.Contains(l, "Restore test"):
			r.Restore = l[strings.Index(l, "Restore test"):]
		}
	}
	if err != nil {
		r.Problems["everything together"] = lastLines(out, 3)
	}
	return r, nil
}
