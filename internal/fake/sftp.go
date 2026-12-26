package fake

import (
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/pkg/sftp"
)

// Files has the node serve files, by their path, as those of instance in project, over SFTP and for reading alone. With nil files it takes a connection and says nothing on it.
func (n *Node) Files(project, instance string, files map[string]string) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.files["/1.0/instances/"+instance+"/sftp?project="+project] = files
}

// serveFiles takes the request's connection over for SFTP, as Incus does, until the client closes it.
func serveFiles(w http.ResponseWriter, files map[string]string) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}

	defer func() { _ = conn.Close() }()

	_, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: sftp\r\nConnection: Upgrade\r\n\r\n")
	if err != nil {
		return
	}

	if files == nil {
		_, _ = io.Copy(io.Discard, conn)

		return
	}

	h := readOnly(files)
	_ = sftp.NewRequestServer(conn, sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}).Serve()
}

// readOnly are files by their path, of which an SFTP client can read the content and nothing else.
type readOnly map[string]string

// Fileread is the content of the file r names.
func (f readOnly) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	content, ok := f[r.Filepath]
	if !ok {
		return nil, os.ErrNotExist
	}

	return strings.NewReader(content), nil
}

// Filewrite refuses.
func (readOnly) Filewrite(*sftp.Request) (io.WriterAt, error) {
	return nil, os.ErrPermission
}

// Filecmd refuses.
func (readOnly) Filecmd(*sftp.Request) error {
	return os.ErrPermission
}

// Filelist refuses.
func (readOnly) Filelist(*sftp.Request) (sftp.ListerAt, error) {
	return nil, os.ErrPermission
}
