package serve

import (
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
)

// Locked lets in only programs that send LM_COVERAGE_KEY as the password, once
// LM_ACCESS_KEYS says that people sign in through the access part. People have
// nothing to do here: every answer holds somebody's insurance.
func Locked(next http.Handler) http.Handler {
	key := os.Getenv("LM_COVERAGE_KEY")
	if key != "" && len(key) < 24 {
		slog.Error("LM_COVERAGE_KEY is shorter than 24 letters, so it is not used")
		key = ""
	} else if key == "" && os.Getenv("LM_ACCESS_KEYS") == "" {
		return next
	}
	if key == "" {
		slog.Warn("LM_COVERAGE_KEY is not set, so the other parts cannot ask anything")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, got, _ := r.BasicAuth()
		if r.URL.Path == "/healthz" || key != "" && subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(failure{Code: "no_key", Message: "Only programs with the key in LM_COVERAGE_KEY may ask."})
	})
}
