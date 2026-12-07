//go:build !dockery_ui

package web

import "net/http"

// Backend-only builds can be used with the Vite development server.
func Handler() http.Handler { return nil }
