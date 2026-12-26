package fake

import (
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/pkg/sftp"
)

// Broken is the content of a file whose read breaks the connection.
const Broken = "\x00broken"

// Files has the node serve files, by their path, as those of instance in project, over SFTP and for reading alone. With nil files it takes a connection and says nothing on it.
func (n *Node) Files(project, instance string, files map[string]string) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.files[sftpRequest(project, instance)] = files
}

// HangUp has the node end the next count connections to the files of instance before SFTP's handshake does, as Incus does while the instance's forkfile exits.
func (n *Node) HangUp(project, instance string, count int) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.hangUps[sftpRequest(project, instance)] = count
}

// sftpRequest is the request for a connection to the files of instance in project.
func sftpRequest(project, instance string) string {
	return "/1.0/instances/" + instance + "/sftp?project=" + project
}

// serveFiles takes the request's connection over for SFTP, as Incus does, until the client closes it. With hangUp it closes it itself after the client's first packet.
func serveFiles(w http.ResponseWriter, files map[string]string, hangUp bool) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}

	defer func() { _ = conn.Close() }()

	_, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: sftp\r\nConnection: Upgrade\r\n\r\n")
	if err != nil {
		return
	}

	if hangUp {
		_, _ = conn.Read(make([]byte, 64))

		return
	}

	if files == nil {
		_, _ = io.Copy(io.Discard, conn)

		return
	}

	h := readOnly{files: files, conn: conn}
	_ = sftp.NewRequestServer(conn, sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}).Serve()
}

// readOnly are files by their path, of which an SFTP client can read the content over conn and nothing else.
type readOnly struct {
	files map[string]string
	conn  io.Closer
}

// Fileread is the content of the file r names.
func (f readOnly) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	content, ok := f.files[r.Filepath]

	switch {
	case !ok:
		return nil, os.ErrNotExist
	case content == Broken:
		return breaking(f), nil
	}

	return strings.NewReader(content), nil
}

// breaking is a file that closes its connection when it is read.
type breaking readOnly

// ReadAt closes the connection.
func (b breaking) ReadAt([]byte, int64) (int, error) {
	_ = b.conn.Close()

	return 0, net.ErrClosed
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
