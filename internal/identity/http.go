package identity

import "net/http"

func APIKeyMiddleware(keys map[string]Identity, next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := keys[r.Header.Get("X-API-Key")]
		if !ok || actor.Subject == "" || actor.TenantID == "" {
			http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(NewContext(r.Context(), actor)))
	})
}
