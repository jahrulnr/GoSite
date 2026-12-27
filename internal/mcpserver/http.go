package mcpserver

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type accessKey struct{}

// Handler serves the protocol over HTTP. Each request stands alone: it brings
// its own token, so a revoked token or a changed scope counts at once.
func (s *Service) Handler(authenticate func(*http.Request) (Access, error)) http.Handler {
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		access, _ := r.Context().Value(accessKey{}).(Access)
		return s.NewServer(access)
	}, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 1 << 20,
		// This check stops web pages from reaching a server that has no login.
		// Here every request needs a token, and the panel usually sits behind
		// a proxy on the same machine, which the check would refuse.
		DisableLocalhostProtection: true,
	})
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		access, err := authenticate(r)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="gosite"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			body, _ := encode(map[string]string{"error": explain(err) + ". Send Authorization: Bearer with a token from the panel, page MCP Integration."})
			_, _ = w.Write([]byte(body + "\n"))
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), accessKey{}, access)))
	}))
}

// ServeStdio serves one client over standard input and output.
func (s *Service) ServeStdio(ctx context.Context, access Access, t mcp.Transport) error {
	err := s.NewServer(access).Run(ctx, t)
	s.Wait()
	return err
}
