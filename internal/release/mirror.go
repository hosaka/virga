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

// Mirror is an HTTP server that serves one release of a store to the nodes of
// an environment, without TLS. [StartMirror] starts one, and [Mirror.Close]
// stops it.
type Mirror struct {
	server  *http.Server
	url     string
	channel string
	stop    func() bool
}

// Handler returns an HTTP handler that serves the release version of the store
// as a server of IncusOS does: an index at /os/index.sjson, and each file of
// the release at /os/<version>/<filename>. It answers GET and HEAD requests
// only.
//
// channel selects the index. If channel is "", the handler serves the stored
// index of the release, as [Store.Index] returns it. Otherwise it serves the
// index in which the release is the newest on channel, as [Store.Newest]
// returns it. A node that follows the channel then finds this release as its
// update, and no newer one.
//
// The handler serves only the files that this index lists for version, and
// answers 404 for every other path. It takes each file from [Store.File], so
// the first request for a file can download it from upstream. If that fails,
// the answer is 502.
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

// StartMirror starts a [Mirror] that serves the release version of the store s,
// as [Store.Handler] does with version and channel. The mirror listens on the
// address host and on a free port. It serves until [Mirror.Close], or until ctx
// ends.
//
// StartMirror returns an error when the store doesn't have the index that the
// handler needs, and when it can't listen on host.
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

// URL returns the base URL of the mirror, in the form http://<host>:<port>/os.
// A node takes it as the server_url of its provider.
func (m *Mirror) URL() string {
	return m.url
}

// Channel returns the channel that [StartMirror] got: the channel on which the
// mirror serves its release as the newest, or "" when the mirror serves the
// stored index of the release.
func (m *Mirror) Channel() string {
	return m.channel
}

// Close stops the mirror and closes its connections, also those with a request
// in progress.
func (m *Mirror) Close() error {
	m.stop()

	err := m.server.Close()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}

	return err
}
