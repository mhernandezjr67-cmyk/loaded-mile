package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"loadedmile/patients/internal/bill"
	"loadedmile/patients/internal/photo"
)

const onePhoto, allPhotos = 15 << 20, 40 << 20

// isPhoto is the one address that takes more than text. It checks what it gets itself.
func isPhoto(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/bill/photo" && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data")
}

func photoOf(r *http.Request) string {
	if r.URL.Query().Get("for") == "income" {
		return "income"
	}
	return "card"
}

func (w *Server) photoPage(rw http.ResponseWriter, r *http.Request, v visit, status int, errKey string) {
	r.PostForm = url.Values{"for": {photoOf(r)}}
	w.showWith(rw, r, v, "photo", status, errKey)
}

// photo takes pictures from a phone. Only a signed-in patient gets this far.
func (w *Server) photo(rw http.ResponseWriter, r *http.Request, v visit) {
	// A phone with a weak signal needs longer than an ordinary form.
	http.NewResponseController(rw).SetReadDeadline(time.Now().Add(3 * time.Minute))
	http.NewResponseController(rw).SetWriteDeadline(time.Now().Add(4 * time.Minute))
	jpegs, err := readPhotos(r)
	if err == nil {
		err = w.S.AddPhotos(r.Context(), v.agency, v.trip, photoOf(r), jpegs)
	}
	if err != nil {
		status, msg := problem(err)
		w.photoPage(rw, r, v, status, msg)
		return
	}
	http.Redirect(rw, r, "/bill?done=photo", http.StatusSeeOther)
}

func readPhotos(r *http.Request) (out [][]byte, err error) {
	big := &bill.Problem{Status: 413, Code: "photo_big", Text: "That photo is too large."}
	parts, err := r.MultipartReader()
	if err != nil {
		return nil, &bill.Problem{Status: 400, Code: "need_photo", Text: "Choose a photo."}
	}
	for {
		p, err := parts.NextPart()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, tooMuch(err, big)
		}
		if p.FormName() != "photo" || p.FileName() == "" {
			continue // an empty box sends a part without a name
		}
		if len(out) == 4 {
			return nil, &bill.Problem{Status: 400, Code: "many_photos", Text: "Send no more than four photos at once."}
		}
		data, err := io.ReadAll(io.LimitReader(p, onePhoto+1))
		if err != nil {
			return nil, tooMuch(err, big)
		}
		if len(data) > onePhoto {
			return nil, big
		}
		j, err := photo.Clean(data) // one at a time, so four large ones never sit here together
		switch {
		case errors.Is(err, photo.ErrBig):
			return nil, big
		case errors.Is(err, photo.ErrKind):
			return nil, &bill.Problem{Status: 400, Code: "photo_kind", Text: "Send a photo as JPEG or PNG."}
		case err != nil:
			return nil, err
		}
		out = append(out, j)
	}
}

func tooMuch(err error, big *bill.Problem) error {
	var m *http.MaxBytesError
	if errors.As(err, &m) {
		return big
	}
	return &bill.Problem{Status: 400, Code: "photo_kind", Text: "The photo did not arrive whole."}
}

// staffPhoto shows one to the office.
func (w *Server) staffPhoto(rw http.ResponseWriter, r *http.Request, p staffPage) {
	j, err := w.S.Photo(r.Context(), p.Agency.ID, r.PathValue("trip"), r.PathValue("id"), p.Who)
	if err != nil {
		status, msg := staffProblem(err)
		http.Error(rw, msg, status)
		return
	}
	rw.Header().Set("Content-Type", "image/jpeg")
	rw.Header().Set("Content-Length", strconv.Itoa(len(j)))
	rw.Write(j)
}
