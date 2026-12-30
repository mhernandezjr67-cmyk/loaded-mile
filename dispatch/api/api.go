package api

import (
	"loadedmile/dispatch/core"
	"net/http"
)

func Handler(s *core.Service) http.Handler { return http.NewServeMux() }
