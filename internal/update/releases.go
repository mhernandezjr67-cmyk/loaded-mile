package update

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Release is one entry on the What's New screen.
type Release struct {
	Version string   `json:"version"`
	Date    string   `json:"date"`
	Notes   []string `json:"notes"`
}

// Releases reads the list inside the page, newest first. The first entry is the
// app's version, so the number on screen, in Windows and in updates always agree.
func Releases(page []byte) ([]Release, error) {
	const open = `<script type="application/json" id="releases">`
	i := bytes.Index(page, []byte(open))
	if i < 0 {
		return nil, errors.New("the page has no release list")
	}
	rest := page[i+len(open):]
	j := bytes.Index(rest, []byte("</script>"))
	if j < 0 {
		return nil, errors.New("the release list never ends")
	}
	var list []Release
	if err := json.Unmarshal(rest[:j], &list); err != nil {
		return nil, fmt.Errorf("release list: %w", err)
	}
	if len(list) == 0 {
		return nil, errors.New("the release list is empty")
	}
	for k, r := range list {
		if !Valid(r.Version) || r.Date == "" || len(r.Notes) == 0 {
			return nil, fmt.Errorf("release %d needs a version like 1.2.3, a date and notes", k+1)
		}
		if k > 0 && !Newer(list[k-1].Version, r.Version) {
			return nil, fmt.Errorf("release %s must be newer than %s", list[k-1].Version, r.Version)
		}
	}
	return list, nil
}
