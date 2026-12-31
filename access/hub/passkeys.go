package hub

import (
	"encoding/json"
	"errors"
	"net/http"

	"loadedmile/access/door"
	"loadedmile/access/gate"
)

// passkeys serves what web/static/passkey.js asks for: a number to sign, and then
// the signature.
func (h *Hub) passkeys(m *http.ServeMux) {
	on := func(route string, f func(w http.ResponseWriter, r *http.Request) (any, error)) {
		m.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			out, err := f(w, r)
			status := 200
			if err != nil {
				text, code := "", "try_again"
				status, text = explain(err)
				var p *door.Problem
				if errors.As(err, &p) {
					code = p.Code
				}
				out = map[string]string{"code": code, "error": text}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(out) //nolint:errcheck // the reader has gone away
		})
	}
	me := func(r *http.Request) (*door.Who, error) {
		return h.Door.Session(r.Context(), read(r, h.cookie("in")), true)
	}
	on("POST /passkey/start", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return h.Door.Challenge(r.Context(), nil)
	})
	on("POST /passkey/signin", func(w http.ResponseWriter, r *http.Request) (any, error) {
		in, err := body[struct {
			door.SignedChallenge
			Next string `json:"next"`
		}](r)
		if err != nil {
			return nil, err
		}
		token, device, err := h.Door.SignInWithPasskey(r.Context(), in.SignedChallenge, door.Try{Device: read(r, h.cookie("device")), Address: h.From(r), Browser: r.UserAgent()})
		if err != nil {
			return nil, err
		}
		h.begin(w, r, token, device)
		return map[string]string{"next": gate.Inside(in.Next)}, nil
	})
	on("POST /account/passkey/start", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		who, err := me(r)
		if err != nil {
			return nil, err
		}
		in, err := body[struct {
			Code string `json:"code"`
		}](r)
		if err != nil {
			return nil, err
		}
		if !who.Fresh {
			if err := h.Door.Confirm(r.Context(), who, in.Code); err != nil {
				return nil, err
			}
		}
		return h.Door.Challenge(r.Context(), who)
	})
	on("POST /account/passkey", func(_ http.ResponseWriter, r *http.Request) (any, error) {
		who, err := me(r)
		if err != nil {
			return nil, err
		}
		in, err := body[door.NewPasskey](r)
		if err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, h.Door.AddPasskey(r.Context(), who, in)
	})
}
