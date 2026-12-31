package web

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"loadedmile/patients/internal/bill"
)

func TestPhotoUploads(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	check(bill.Migrate(ctx, dsn))
	s, err := bill.Open(ctx, dsn, "https://bill.example.com")
	check(err)
	defer s.DB.Close()
	id := strings.ToLower(bill.NewID("pic"))
	check(s.StartAgency(ctx, bill.Staff{ID: "x"}, id, "Agency", "555-010-0100", "1 Example Road, Pecan, TX 75000", "America/Chicago"))
	h := New(s)
	send := func(cookie string, files ...[]byte) (int, string) {
		var b bytes.Buffer
		m := multipart.NewWriter(&b)
		for _, f := range files {
			p, _ := m.CreateFormFile("photo", "\"><script>.jpg")
			p.Write(f)
		}
		m.Close()
		r := httptest.NewRequest("POST", "/bill/photo?for=card", &b)
		r.Header.Set("Content-Type", m.FormDataContentType())
		r.AddCookie(&http.Cookie{Name: "bill", Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String() + rec.Header().Get("Location")
	}
	var pic bytes.Buffer
	png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 40, 20)))
	if code, to := send("nobody", pic.Bytes()); code != 303 || to != "/" {
		t.Error("somebody who is not signed in:", code, to)
	}
	// What the reader makes of what it gets, without a bill.
	try := func(files ...[]byte) string {
		var b bytes.Buffer
		m := multipart.NewWriter(&b)
		for _, f := range files {
			p, _ := m.CreateFormFile("photo", "a.jpg")
			p.Write(f)
		}
		m.WriteField("photo", "no file")
		m.Close()
		r := httptest.NewRequest("POST", "/bill/photo", &b)
		r.Header.Set("Content-Type", m.FormDataContentType())
		r.Body = http.MaxBytesReader(httptest.NewRecorder(), r.Body, allPhotos)
		out, err := readPhotos(r)
		if err != nil {
			_, key := problem(err)
			return key
		}
		return strings.Repeat("ok ", len(out))
	}
	huge := make([]byte, onePhoto+1)
	for name, c := range map[string]struct {
		files [][]byte
		want  string
	}{
		"none": {nil, ""}, "two": {[][]byte{pic.Bytes(), pic.Bytes()}, "ok ok "}, "text": {[][]byte{[]byte("hello")}, "err.photo_kind"}, "too large": {[][]byte{huge}, "err.photo_big"},
		"five": {[][]byte{pic.Bytes(), pic.Bytes(), pic.Bytes(), pic.Bytes(), pic.Bytes()}, "err.many_photos"},
	} {
		if got := try(c.files...); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// Only this one address takes more than text and more than 1 MB.
	for path, want := range map[string]int{"/bill/insurance": 413, "/bill/photo/": 413, "/": 413} {
		r := httptest.NewRequest("POST", path, bytes.NewReader(make([]byte, 2<<20)))
		r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("%s took 2 MB: %d", path, rec.Code)
		}
	}
}
