package web

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"os"
)

// ProgramKey reads the key with which other programs of this computer get in while the
// sign-in is on. They send it as the password in the address, such as
// http://rounds:KEY@127.0.0.1:8410.
func ProgramKey(setting string) string {
	k := os.Getenv(setting)
	if k != "" && len(k) < 24 {
		slog.Error("the key for programs is shorter than 24 letters, so it is not used", "setting", setting)
		return ""
	}
	return k
}

type asProgram struct{}

// program gives the request of another program that sent the key, or nil.
func (s *Server) program(r *http.Request) *http.Request {
	name, key, ok := r.BasicAuth()
	if !ok || s.Programs == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.Programs)) != 1 {
		return nil
	}
	if name == "" {
		name = "another program"
	}
	return r.WithContext(context.WithValue(r.Context(), asProgram{}, name))
}

// from is the name of the program that asks, or empty when a person does.
func from(r *http.Request) string {
	name, _ := r.Context().Value(asProgram{}).(string)
	return name
}
