package release

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
)

const mirrorPrefix = "/os/"

// Mirror serves one release of a store over plain HTTP.
type Mirror struct {
	server  *http.Server
	url     string
	channel string
	stop    func() bool
}

// Handler serves /os/index.sjson and the files that index lists for version. The index is the one in which version is the newest on channel, the stored index of version when channel is empty.
func (s *Store) Handler(version, channel string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

			return
		}

		rest, ok := strings.CutPrefix(r.URL.Path, mirrorPrefix)
		if !ok {
			http.NotFound(w, r)

			return
		}

		idx, err := s.mirrored(version, channel)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}

		if rest == indexFile {
			_, _ = w.Write(idx.Signed)

			return
		}

		// The request only selects an entry of the index, its text never becomes a path.
		v, filename, _ := strings.Cut(rest, "/")

		f, ok := idx.File(v, filename)
		if v != version || !ok {
			http.NotFound(w, r)

			return
		}

		path, err := s.File(r.Context(), version, f.Filename)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)

			return
		}

		file, err := os.Open(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}

		defer file.Close()

		info, err := file.Stat()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", info.ModTime(), file)
	})
}

// mirrored is the index a mirror of version on channel serves.
func (s *Store) mirrored(version, channel string) (*Index, error) {
	if channel == "" {
		return s.Index(version)
	}

	return s.Newest(version, channel)
}

// StartMirror serves a stored release as Handler does on host, on a free port, until Close or until ctx ends.
func StartMirror(ctx context.Context, s *Store, version, channel, host string) (*Mirror, error) {
	_, err := s.mirrored(version, channel)
	if err != nil {
		return nil, err
	}

	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return nil, err
	}

	server := &http.Server{
		Handler:     s.Handler(version, channel),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	m := &Mirror{server: server, url: "http://" + l.Addr().String() + "/os", channel: channel}
	m.stop = context.AfterFunc(ctx, func() { _ = server.Close() })

	go func() { _ = server.Serve(l) }()

	return m, nil
}

// URL is the mirror's base URL, what a node's provider seed names as server_url.
func (m *Mirror) URL() string {
	return m.url
}

// Channel is the channel the mirror serves its release as the newest of, empty when it serves the release's stored index.
func (m *Mirror) Channel() string {
	return m.channel
}

// Close stops the mirror.
func (m *Mirror) Close() error {
	m.stop()

	err := m.server.Close()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}

	return err
}
