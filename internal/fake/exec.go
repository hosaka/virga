package fake

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/ws"
)

// execFunc is what a command in an instance comes to.
type execFunc func(command []string) (code int, stdout, stderr string)

// execSockets are the names of the websockets of a command: stdin, stdout, stderr and the control one.
var execSockets = []string{"0", "1", "2", api.SecretNameControl}

// Exec has the node answer a command in the instance with what fn gives, over the exec API's websockets.
func (n *Node) Exec(project, instance string, fn func(command []string) (code int, stdout, stderr string)) {
	n.mu.Lock()
	n.execs[project+"/"+instance] = fn
	n.mu.Unlock()

	n.HandleFunc("/1.0/instances/"+instance+"/exec", func(r *http.Request) (int, any) { return n.startExec(r, instance) })
}

// startExec answers a POST that starts a command with its operation, as Incus does with wait-for-websocket.
func (n *Node) startExec(r *http.Request, instance string) (int, any) {
	n.mu.Lock()
	fn := n.execs[cmp.Or(r.URL.Query().Get("project"), api.ProjectDefaultName)+"/"+instance]
	n.started++
	id := fmt.Sprintf("exec-%d", n.started)
	n.mu.Unlock()

	if fn == nil {
		return http.StatusNotFound, "Instance not found"
	}

	var post api.InstanceExecPost

	err := json.NewDecoder(r.Body).Decode(&post)
	if err != nil || !post.WaitForWS {
		return http.StatusBadRequest, "not a command over websockets"
	}

	e := &execution{id: id, command: post.Command, fn: fn, sockets: map[string]socket{}, done: make(chan struct{})}
	running := api.Operation{ID: id, Class: api.OperationClassWebsocket, Status: api.Running.String(), StatusCode: api.Running}

	n.HandleFunc("/1.0/operations/"+id+"/wait", func(r *http.Request) (int, any) {
		select {
		case <-e.done:
			ended := running
			ended.Status, ended.StatusCode, ended.Metadata = api.Success.String(), api.Success, map[string]any{"return": e.code}

			return http.StatusOK, ended
		case <-r.Context().Done():
			return http.StatusOK, running
		}
	})

	n.mu.Lock()
	n.upgrades["/1.0/operations/"+id+"/websocket"] = e.connect
	n.mu.Unlock()

	fds := map[string]any{}
	for _, name := range execSockets {
		fds[name] = e.secret(name)
	}

	created := running
	created.Metadata = map[string]any{"fds": fds}

	return http.StatusAccepted, created
}

// execution is a command whose websockets the client connects to.
type execution struct {
	id      string
	command []string
	fn      execFunc

	mu      sync.Mutex
	sockets map[string]socket // by name

	done chan struct{} // closed once code is set and the output is sent
	code int
}

// socket is a websocket as a stream, with the connection under it.
type socket struct {
	io.ReadWriteCloser // Close ends the stream and leaves the connection open

	conn io.Closer
}

func (e *execution) secret(name string) string {
	return e.id + "-" + name
}

// connect takes one of the command's websockets, and runs the command once it has them all, as Incus does.
func (e *execution) connect(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Query().Get("secret"), e.id+"-")

	conn, err := ws.Upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.sockets[name] = socket{ReadWriteCloser: ws.NewWrapper(conn), conn: conn}

	if len(e.sockets) == len(execSockets) {
		go e.run()
	}
}

// run reads stdin to its end, sends what the command wrote and ends the operation.
func (e *execution) run() {
	_, _ = io.Copy(io.Discard, e.sockets["0"])

	code, stdout, stderr := e.fn(e.command)

	for name, output := range map[string]string{"1": stdout, "2": stderr} {
		_, _ = io.WriteString(e.sockets[name], output)
		_ = e.sockets[name].Close()
	}

	e.code = code
	close(e.done)

	for _, s := range e.sockets {
		_ = s.conn.Close()
	}
}
