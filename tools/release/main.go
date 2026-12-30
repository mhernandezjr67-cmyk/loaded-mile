// Release tool. See docs/RELEASING.md.
//
//	version                     print the version from the page
//	keygen -private FILE        make the signing key once and print the public half
//	zip -exe FILE -out FILE     pack the program for a first download
//	pack -exe FILE -out DIR     make the folder to publish, signed with UPDATE_SIGNING_KEY
//	verify -dir DIR -key KEY    check a folder the way the app will
package main

import (
	"archive/zip"
	"compress/flate"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"loadedmile/demo/internal/update"
)

func main() {
	if len(os.Args) < 2 {
		fail(errors.New("say what to do: version, keygen, zip, pack or verify"))
	}
	f := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	exe := f.String("exe", "Loaded Mile Demo.exe", "the built program")
	out := f.String("out", "", "where to write")
	dir := f.String("dir", "release", "folder to check")
	private := f.String("private", "", "new file for the private key")
	page := f.String("page", "dist/index.html", "the page the version comes from")
	key := f.String("key", "", "public key, if not the one in updates.json")
	f.Parse(os.Args[2:])
	var err error
	switch os.Args[1] {
	case "version":
		var r []update.Release
		if r, err = releases(*page); err == nil {
			fmt.Println(r[0].Version)
		}
	case "keygen":
		err = keygen(*private)
	case "zip":
		err = pack(*exe, *out)
	case "pack":
		err = release(*exe, *out, *page, *key)
	case "verify":
		err = verify(*dir, *key)
	default:
		err = fmt.Errorf("unknown step %q", os.Args[1])
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) { fmt.Fprintln(os.Stderr, "release:", err); os.Exit(1) }

func releases(page string) ([]update.Release, error) {
	b, err := os.ReadFile(page)
	if err != nil {
		return nil, err
	}
	return update.Releases(b)
}

func keygen(path string) error {
	if path == "" {
		return errors.New("name a file outside the project with -private")
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // never overwrites a key
	if err != nil {
		return err
	}
	fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed()))
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return f.Close()
}

func pack(exe, out string) error {
	in, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	z := zip.NewWriter(f)
	z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestCompression) })
	w, err := z.Create("Loaded Mile Demo.exe")
	if err == nil {
		_, err = io.Copy(w, in)
	}
	return errors.Join(err, z.Close(), f.Close())
}

func publicKey(flagged string) (ed25519.PublicKey, error) {
	if flagged == "" {
		b, err := os.ReadFile("updates.json")
		if err != nil {
			return nil, err
		}
		var c struct{ PublicKey string }
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, err
		}
		flagged = c.PublicKey
	}
	k, err := base64.StdEncoding.DecodeString(flagged)
	if err != nil || len(k) != ed25519.PublicKeySize {
		return nil, errors.New("updates.json has no public key yet, see docs/RELEASING.md")
	}
	return k, nil
}

func release(exe, out, page, flagged string) error {
	list, err := releases(page)
	if err != nil {
		return err
	}
	pub, err := publicKey(flagged)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(os.Getenv("UPDATE_SIGNING_KEY"))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("UPDATE_SIGNING_KEY is missing or the wrong length")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	if !pub.Equal(priv.Public()) {
		return errors.New("the private key does not match the public key inside the app, so no copy would accept this update")
	}
	body, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if len(body) < 2 || string(body[:2]) != "MZ" {
		return fmt.Errorf("%s is not a Windows program", exe)
	}
	sum := sha256.Sum256(body)
	v := list[0].Version
	m := update.Manifest{App: update.App, Version: v, Released: list[0].Date, File: "Loaded-Mile-Demo-" + v + ".exe",
		Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:]), Notes: list[0].Notes}
	sealed, err := update.Seal(priv, m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, m.File), body, 0o644); err != nil {
		return err
	}
	if err := pack(exe, filepath.Join(out, "Loaded-Mile-Demo.zip")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, update.ManifestName), sealed, 0o644); err != nil {
		return err
	}
	fmt.Printf("%s %s\n%s  %s\n", update.App, v, m.SHA256, m.File)
	return nil
}

func verify(dir, flagged string) error {
	pub, err := publicKey(flagged)
	if err != nil {
		return err
	}
	s := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer s.Close()
	tmp, err := os.MkdirTemp("", "lm-verify")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	c, err := update.NewClient(s.URL, pub, "0.0.0", tmp)
	if err != nil {
		return err
	}
	m, err := c.Check(context.Background())
	if err != nil {
		return err
	}
	if m == nil {
		return errors.New("no version found")
	}
	if _, err := c.Download(context.Background(), m, nil); err != nil {
		return err
	}
	fmt.Printf("ok: a copy of the app would accept version %s\n", m.Version)
	return nil
}
