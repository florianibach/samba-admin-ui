package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"strings"
)

func adminAuth(user, passwordFile string) (func(http.Handler) http.Handler, error) {
	csrf := http.NewCrossOriginProtection()
	if passwordFile == "" {
		return csrf.Handler, nil
	}
	if strings.TrimSpace(user) == "" || strings.ContainsAny(user, ":\r\n") {
		return nil, fmt.Errorf("invalid UI_ADMIN_USER")
	}
	contents, err := os.ReadFile(passwordFile)
	if err != nil {
		return nil, fmt.Errorf("read UI_ADMIN_PASSWORD_FILE: %w", err)
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(contents), "\n"), "\r")
	if len(password) < 20 || strings.TrimSpace(password) == "" || strings.ContainsAny(password, "\r\n\x00") {
		return nil, fmt.Errorf("admin password must be a single line of at least 20 bytes")
	}
	wantUser := sha256.Sum256([]byte(user))
	wantPass := sha256.Sum256([]byte(password))
	return func(next http.Handler) http.Handler {
		protected := csrf.Handler(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			u, p, ok := r.BasicAuth()
			gotUser := sha256.Sum256([]byte(u))
			gotPass := sha256.Sum256([]byte(p))
			if !ok || (subtle.ConstantTimeCompare(wantUser[:], gotUser[:])&subtle.ConstantTimeCompare(wantPass[:], gotPass[:])) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="Samba Admin UI", charset="UTF-8"`)
				http.Error(w, "Authentication required", http.StatusUnauthorized)
				return
			}
			protected.ServeHTTP(w, r)
		})
	}, nil
}
