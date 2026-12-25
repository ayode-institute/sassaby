// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package control exposes Sassaby's predicate and transaction operations to
// local clients over a Unix domain socket. The socket is the only supported
// control boundary: the mount daemon owns the store and its per-table mutation
// locks, so selection, deletion and transactions must execute there rather
// than in a client process.
package control

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ayode-institute/sassaby/internal/predicate"
	"github.com/ayode-institute/sassaby/internal/store"
)

// ProtocolVersion is the request/response schema version.
const ProtocolVersion = 1

// SocketMode is the permissions of the control socket. Only the mounting user
// may connect; the server additionally verifies the peer UID.
const SocketMode os.FileMode = 0600

const (
	maxRequestBytes   = 64 << 10
	maxResponseBytes  = 16 << 20
	maxTransactionOps = 256
	ioTimeout         = 30 * time.Second
)

// Request is one control operation.
type Request struct {
	V         int                   `json:"v"`
	Op        string                `json:"op"`
	Path      string                `json:"path"`
	Where     string                `json:"where,omitempty"`
	IfVersion string                `json:"ifVersion,omitempty"`
	Ops       []store.TransactionOp `json:"ops,omitempty"`
}

// Response is the result of one control operation.
type Response struct {
	Version string                    `json:"version,omitempty"`
	Roots   []string                  `json:"roots,omitempty"`
	Records []json.RawMessage         `json:"records,omitempty"`
	Count   int                       `json:"count,omitempty"`
	Results []store.TransactionResult `json:"results,omitempty"`
	Errno   string                    `json:"errno,omitempty"`
	Error   string                    `json:"error,omitempty"`
}

// Error is a control-protocol failure carrying its errno name.
type Error struct {
	Errno   string
	Message string
}

func (e *Error) Error() string {
	if e.Errno == "" {
		return e.Message
	}
	return e.Errno + ": " + e.Message
}

// errnoName maps a store or predicate failure to the protocol's stable name.
func errnoName(err error) string {
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, os.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, syscall.ESTALE):
		return "ESTALE"
	case errors.Is(err, syscall.EINVAL):
		return "EINVAL"
	case errors.Is(err, syscall.EACCES):
		return "EACCES"
	case errors.Is(err, syscall.EEXIST), errors.Is(err, os.ErrExist):
		return "EEXIST"
	case errors.Is(err, syscall.ENOTDIR):
		return "ENOTDIR"
	case errors.Is(err, syscall.EFBIG):
		return "EFBIG"
	default:
		return "EIO"
	}
}

// Server is one mount daemon's control listener.
type Server struct {
	store    *store.Store
	path     string
	listener *net.UnixListener
	wg       sync.WaitGroup
	once     sync.Once
	mu       sync.Mutex
	conns    map[*net.UnixConn]struct{}
	roots    []string
	closing  bool
	err      error
}

// Serve starts a control server for s at path.
//
// The path must be absolute. An existing socket is accepted only when no other
// process answers on it; a live socket is refused rather than replaced.
func Serve(s *store.Store, path string, roots ...string) (*Server, error) {
	if s == nil {
		return nil, fmt.Errorf("control server needs a store")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("control socket path must be a clean absolute path")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("control socket %s exists and is not a socket", path)
		}
		conn, dialErr := net.DialTimeout("unix", path, 200*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return nil, fmt.Errorf("control socket %s is already in use", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale control socket %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect control socket %s: %w", path, err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on control socket %s: %w", path, err)
	}
	listener.SetUnlinkOnClose(true)
	if err := os.Chmod(path, SocketMode); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("set control socket permissions: %w", err)
	}
	srv := &Server{store: s, path: path, listener: listener, conns: map[*net.UnixConn]struct{}{}, roots: append([]string(nil), roots...)}
	srv.wg.Add(1)
	go srv.serve()
	return srv, nil
}

// Path returns the socket path.
func (s *Server) Path() string { return s.path }

// Close stops the listener, waits for in-flight requests and removes the
// socket. It is safe to call more than once.
func (s *Server) Close() error {
	var err error
	s.once.Do(func() {
		s.mu.Lock()
		s.closing = true
		s.mu.Unlock()
		if s.listener != nil {
			err = s.listener.Close()
		}
		s.mu.Lock()
		for conn := range s.conns {
			_ = conn.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
		_ = os.Remove(s.path)
	})
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// Err returns the accept-loop failure, if any.
func (s *Server) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *Server) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.mu.Lock()
			s.err = err
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			_ = conn.Close()
			continue
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.conns, conn)
				s.mu.Unlock()
			}()
			s.handle(conn)
		}()
	}
}

func (s *Server) handle(conn *net.UnixConn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(ioTimeout))
	uid, err := peerUID(conn)
	if err != nil || uid != uint32(os.Getuid()) {
		return
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), maxRequestBytes)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			writeResponse(conn, Response{Errno: "EINVAL", Error: "invalid request: " + err.Error()})
		}
		return
	}
	var request Request
	if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
		writeResponse(conn, Response{Errno: "EINVAL", Error: "invalid request: " + err.Error()})
		return
	}
	if request.Op == "transact" {
		s.handleTransact(conn, request)
		return
	}
	response := s.execute(request)
	encoded, err := encodeResponse(response)
	if err != nil {
		writeResponse(conn, Response{Errno: errnoName(err), Error: responseError(err)})
		return
	}
	_, _ = conn.Write(encoded)
}

func encodeResponse(response Response) ([]byte, error) {
	encoded, err := json.Marshal(response)
	if err != nil {
		return nil, fmt.Errorf("%w: encode response: %v", syscall.EIO, err)
	}
	if len(encoded)+1 > maxResponseBytes {
		return nil, syscall.EFBIG
	}
	return append(encoded, '\n'), nil
}

func responseError(err error) string {
	if errors.Is(err, syscall.EFBIG) {
		return "response exceeds the control limit"
	}
	return err.Error()
}

func (s *Server) handleTransact(conn *net.UnixConn, request Request) {
	if request.V != ProtocolVersion {
		writeResponse(conn, Response{Errno: "EINVAL", Error: fmt.Sprintf("unsupported protocol version %d", request.V)})
		return
	}
	if len(request.Ops) == 0 {
		writeResponse(conn, Response{Errno: "EINVAL", Error: "transaction requires at least one operation"})
		return
	}
	if len(request.Ops) > maxTransactionOps {
		writeResponse(conn, Response{Errno: "EFBIG", Error: fmt.Sprintf("transaction exceeds %d operations", maxTransactionOps)})
		return
	}
	prepared, err := s.store.PrepareTransaction(request.Ops)
	if err != nil {
		writeResponse(conn, Response{Errno: errnoName(err), Error: err.Error()})
		return
	}
	defer prepared.Abort()
	encoded, err := encodeResponse(Response{Results: prepared.Results()})
	if err != nil {
		writeResponse(conn, Response{Errno: errnoName(err), Error: responseError(err)})
		return
	}
	if err := prepared.Commit(); err != nil {
		writeResponse(conn, Response{Errno: errnoName(err), Error: err.Error()})
		return
	}
	_, _ = conn.Write(encoded)
}

func (s *Server) execute(request Request) Response {
	if request.V != ProtocolVersion {
		return Response{Errno: "EINVAL", Error: fmt.Sprintf("unsupported protocol version %d", request.V)}
	}
	switch request.Op {
	case "info":
		return Response{Roots: append([]string(nil), s.roots...)}
	case "select", "delete":
	default:
		return Response{Errno: "EINVAL", Error: fmt.Sprintf("unknown operation %q", request.Op)}
	}
	if strings.TrimSpace(request.Path) == "" {
		return Response{Errno: "EINVAL", Error: "path is required"}
	}
	filter, err := predicate.Parse(request.Where)
	if err != nil {
		return Response{Errno: "EINVAL", Error: err.Error()}
	}
	switch request.Op {
	case "select":
		records, version, err := s.store.SelectWhere(request.Path, filter)
		if err != nil {
			return Response{Errno: errnoName(err), Error: err.Error()}
		}
		return Response{Version: version, Records: records, Count: len(records)}
	case "delete":
		records, version, err := s.store.DeleteWhere(request.Path, filter, request.IfVersion)
		if err != nil {
			return Response{Errno: errnoName(err), Error: err.Error()}
		}
		return Response{Version: version, Records: records, Count: len(records)}
	}
	return Response{Errno: "EINVAL", Error: "unknown operation"}
}

func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	var callErr error
	if err := raw.Control(func(fd uintptr) {
		credential, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			callErr = err
			return
		}
		uid = credential.Uid
	}); err != nil {
		return 0, err
	}
	return uid, callErr
}

func writeResponse(conn *net.UnixConn, response Response) {
	encoded, err := json.Marshal(response)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(encoded, '\n'))
}

// Client is a local control client.
type Client struct {
	path string
}

// NewClient names one control socket. The path is validated when the client
// dials, so a missing socket is reported as a connection error.
func NewClient(path string) (*Client, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("control socket path is required")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("control socket path must be a clean absolute path")
	}
	return &Client{path: path}, nil
}

// Info returns the roots the server considers its store and mount. A transfer
// destination under any of them is refused by the CLI.
func (c *Client) Info() ([]string, error) {
	response, err := c.call(Request{V: ProtocolVersion, Op: "info"})
	if err != nil {
		return nil, err
	}
	return response.Roots, nil
}

// Select returns matching records and the source version.
func (c *Client) Select(path, where string) ([]json.RawMessage, string, error) {
	response, err := c.call(Request{V: ProtocolVersion, Op: "select", Path: path, Where: where})
	if err != nil {
		return nil, "", err
	}
	return response.Records, response.Version, nil
}

// Delete removes matching records. An empty ifVersion deletes the current
// match; a non-empty version makes the operation conditional.
func (c *Client) Delete(path, where, ifVersion string) ([]json.RawMessage, string, error) {
	response, err := c.call(Request{V: ProtocolVersion, Op: "delete", Path: path, Where: where, IfVersion: ifVersion})
	if err != nil {
		return nil, "", err
	}
	return response.Records, response.Version, nil
}

// Transact executes an ordered batch of whole-table operations atomically.
func (c *Client) Transact(ops []store.TransactionOp) ([]store.TransactionResult, error) {
	response, err := c.call(Request{V: ProtocolVersion, Op: "transact", Ops: ops})
	if err != nil {
		return nil, err
	}
	return response.Results, nil
}

func (c *Client) call(request Request) (Response, error) {
	conn, err := net.DialTimeout("unix", c.path, 5*time.Second)
	if err != nil {
		return Response{}, fmt.Errorf("connect to control socket %s: %w", c.path, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(ioTimeout))
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return Response{}, fmt.Errorf("send control request: %w", err)
	}
	var response Response
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&response); err != nil {
		return Response{}, fmt.Errorf("read control response: %w", err)
	}
	if response.Errno != "" {
		return Response{}, &Error{Errno: response.Errno, Message: response.Error}
	}
	return response, nil
}
