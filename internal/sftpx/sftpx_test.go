package sftpx

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type sftpTestServer struct {
	ln            net.Listener
	signer        ssh.Signer
	mu            sync.Mutex
	opened        int
	subsystemGate <-chan struct{}
	handlers      *sftp.Handlers
}

func newSFTPTestServer(t *testing.T, root string) *sftpTestServer {
	return newSFTPTestServerWithHandlers(t, root, nil)
}

func newSFTPTestServerWithHandlers(t *testing.T, root string, handlers *sftp.Handlers) *sftpTestServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if c.User() == "deploy" && string(pass) == "secret" && c.SessionID() != nil {
			return nil, nil
		}
		return nil, errors.New("bad credentials")
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &sftpTestServer{ln: ln, signer: signer, handlers: handlers}
	go s.serve(t, cfg, root)
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *sftpTestServer) serve(t *testing.T, cfg *ssh.ServerConfig, root string) {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
			if err != nil {
				return
			}
			defer conn.Close()
			go ssh.DiscardRequests(reqs)
			for nch := range chans {
				if nch.ChannelType() != "session" {
					_ = nch.Reject(ssh.UnknownChannelType, "session only")
					continue
				}
				ch, creqs, err := nch.Accept()
				if err != nil {
					continue
				}
				go s.session(t, ch, creqs, root)
			}
		}(nc)
	}
}

func (s *sftpTestServer) session(t *testing.T, ch ssh.Channel, reqs <-chan *ssh.Request, root string) {
	defer ch.Close()
	for req := range reqs {
		if req.Type != "subsystem" {
			_ = req.Reply(false, nil)
			continue
		}
		var p struct{ Name string }
		if err := ssh.Unmarshal(req.Payload, &p); err != nil || p.Name != "sftp" {
			_ = req.Reply(false, nil)
			continue
		}
		s.mu.Lock()
		gate := s.subsystemGate
		s.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-t.Context().Done():
				return
			}
		}
		s.mu.Lock()
		s.opened++
		handlers := s.handlers
		s.mu.Unlock()
		_ = req.Reply(true, nil)
		if handlers != nil {
			requestServer := sftp.NewRequestServer(ch, *handlers, sftp.WithStartDirectory("/"))
			_ = requestServer.Serve()
			_ = requestServer.Close()
			return
		}
		server, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
		if err != nil {
			return
		}
		_ = server.Serve()
		_ = server.Close()
		return
	}
}

func dialTestClient(t *testing.T, server *sftpTestServer) *ssh.Client {
	return dialClientAddress(t, server.ln.Addr().String(), server.signer.PublicKey())
}

func dialClientAddress(t *testing.T, addr string, hostKey ssh.PublicKey) *ssh.Client {
	t.Helper()
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "deploy",
		Auth:            []ssh.AuthMethod{ssh.Password("secret")},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
		Timeout:         0,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestSFTPSubsystemListsUploadsAndDownloads(t *testing.T) {
	root := t.TempDir()
	server := newSFTPTestServer(t, root)
	client := dialTestClient(t, server)
	fs, err := New(client)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	if err := fs.Mkdir("incoming", 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := fs.Create("incoming/report.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "hello sftp\n"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir("incoming")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "report.txt" {
		t.Fatalf("entries = %#v", entries)
	}
	r, err := fs.Open("incoming/report.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "hello sftp\n" {
		t.Fatalf("download = %q", b)
	}
	onDisk, err := os.ReadFile(filepath.Join(root, "incoming", "report.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != "hello sftp\n" {
		t.Fatalf("server file = %q", onDisk)
	}
	server.mu.Lock()
	opened := server.opened
	server.mu.Unlock()
	if opened != 1 {
		t.Fatalf("subsystem opens = %d, want 1", opened)
	}
}

func TestSFTPSubsystemRejectsOtherSubsystemName(t *testing.T) {
	root := t.TempDir()
	server := newSFTPTestServer(t, root)
	client := dialTestClient(t, server)
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.RequestSubsystem("not-sftp"); err == nil || !strings.Contains(err.Error(), "subsystem request failed") {
		t.Fatalf("unexpected subsystem error = %v", err)
	}
}

func TestSFTPSubsystemSupportsConfiguredPacketSizes(t *testing.T) {
	for _, kib := range []int{32, 64, 128} {
		kib := kib
		t.Run(fmt.Sprintf("%dKiB", kib), func(t *testing.T) {
			root := t.TempDir()
			server := newSFTPTestServer(t, root)
			client := dialTestClient(t, server)
			packet := kib * 1024
			fs, err := NewWithOptions(client, Options{PacketSize: packet})
			if err != nil {
				t.Fatal(err)
			}
			defer fs.Close()

			payload := bytes.Repeat([]byte{byte(kib)}, 512*1024+137)
			w, err := fs.Create("bulk.bin")
			if err != nil {
				t.Fatal(err)
			}
			for off := 0; off < len(payload); off += packet {
				end := off + packet
				if end > len(payload) {
					end = len(payload)
				}
				n, err := w.Write(payload[off:end])
				if err != nil || n != end-off {
					t.Fatalf("packet %d write at %d: n=%d err=%v", kib, off, n, err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}

			r, err := fs.Open("bulk.bin")
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			got := make([]byte, len(payload))
			for off := 0; off < len(got); {
				buf := got[off:]
				if len(buf) > packet {
					buf = buf[:packet]
				}
				n, readErr := r.Read(buf)
				off += n
				if readErr != nil {
					if errors.Is(readErr, io.EOF) && off == len(got) {
						break
					}
					t.Fatalf("packet %d read at %d: n=%d err=%v", kib, off, n, readErr)
				}
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("packet %d content mismatch", kib)
			}
		})
	}
}

func TestSFTPOpenFileTruncateSyncAndExclusiveCreate(t *testing.T) {
	root := t.TempDir()
	server := newSFTPTestServer(t, root)
	client := dialTestClient(t, server)
	fs, err := New(client)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	raw, err := fs.OpenFile("edit.bin", os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	file, ok := raw.(interface {
		io.WriterAt
		io.Reader
		io.Seeker
		Truncate(int64) error
		Sync() error
	})
	if !ok {
		t.Fatalf("OpenFile result %T lacks POSIX file capabilities", raw)
	}
	if _, err := file.WriteAt([]byte("abcdefgh"), 2); err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(6); err != nil {
		t.Fatal(err)
	}
	if err := file.Sync(); err != nil {
		var status *sftp.StatusError
		if !errors.As(err, &status) || status.Code != 8 {
			t.Fatalf("unexpected Sync error: %v", err)
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 0, 'a', 'b', 'c', 'd'}
	if !bytes.Equal(got, want) {
		t.Fatalf("OpenFile content = %v, want %v", got, want)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	conflict, err := fs.CreateExclusive("edit.bin")
	if err == nil {
		_ = conflict.Close()
		t.Fatal("exclusive create replaced an existing file")
	}
	onDisk, err := os.ReadFile(filepath.Join(root, "edit.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, want) {
		t.Fatalf("existing file was modified by failed exclusive create: %v", onDisk)
	}
	created, err := fs.CreateExclusive("fresh.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(created, "fresh"); err != nil {
		t.Fatal(err)
	}
	if err := created.Close(); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(filepath.Join(root, "fresh.bin")); err != nil || string(content) != "fresh" {
		t.Fatalf("exclusive create content = %q err=%v", content, err)
	}
}

type sftpRequestConcurrency struct {
	activeReads  atomic.Int32
	maxReads     atomic.Int32
	activeWrites atomic.Int32
	maxWrites    atomic.Int32
	delay        time.Duration
}

func (c *sftpRequestConcurrency) enter(active, max *atomic.Int32) {
	n := active.Add(1)
	for {
		old := max.Load()
		if n <= old || max.CompareAndSwap(old, n) {
			break
		}
	}
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
}

type trackingFileReader struct {
	inner sftp.FileReader
	stats *sftpRequestConcurrency
}

func (r trackingFileReader) Fileread(req *sftp.Request) (io.ReaderAt, error) {
	file, err := r.inner.Fileread(req)
	if err != nil {
		return nil, err
	}
	return trackingReaderAt{inner: file, stats: r.stats}, nil
}

type trackingReaderAt struct {
	inner io.ReaderAt
	stats *sftpRequestConcurrency
}

func (r trackingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	r.stats.enter(&r.stats.activeReads, &r.stats.maxReads)
	defer r.stats.activeReads.Add(-1)
	return r.inner.ReadAt(p, off)
}

type trackingFileWriter struct {
	inner sftp.FileWriter
	stats *sftpRequestConcurrency
}

func (w trackingFileWriter) Filewrite(req *sftp.Request) (io.WriterAt, error) {
	file, err := w.inner.Filewrite(req)
	if err != nil {
		return nil, err
	}
	return trackingWriterAt{inner: file, stats: w.stats}, nil
}

type trackingWriterAt struct {
	inner io.WriterAt
	stats *sftpRequestConcurrency
}

func (w trackingWriterAt) WriteAt(p []byte, off int64) (int, error) {
	w.stats.enter(&w.stats.activeWrites, &w.stats.maxWrites)
	defer w.stats.activeWrites.Add(-1)
	return w.inner.WriteAt(p, off)
}

func TestSFTPSequentialOperationsDoNotFanOutHiddenRequests(t *testing.T) {
	stats := &sftpRequestConcurrency{delay: 4 * time.Millisecond}
	handlers := sftp.InMemHandler()
	handlers.FileGet = trackingFileReader{inner: handlers.FileGet, stats: stats}
	handlers.FilePut = trackingFileWriter{inner: handlers.FilePut, stats: stats}
	server := newSFTPTestServerWithHandlers(t, "", &handlers)
	client := dialTestClient(t, server)
	fs, err := NewWithOptions(client, Options{PacketSize: 32 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	payload := bytes.Repeat([]byte("fanout-check"), 48*1024)
	writer, err := fs.Create("bulk.bin")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("single bulk write = %d, %v", n, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if got := stats.maxWrites.Load(); got != 1 {
		t.Fatalf("hidden concurrent SFTP writes = %d, want 1", got)
	}

	reader, err := fs.Open("bulk.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got := make([]byte, len(payload))
	if n, err := reader.Read(got); err != nil || n != len(got) {
		t.Fatalf("single bulk read = %d, %v", n, err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("bulk read content mismatch")
	}
	if got := stats.maxReads.Load(); got != 1 {
		t.Fatalf("hidden concurrent SFTP reads = %d, want 1", got)
	}
}

func TestSFTPNewWithOptionsContextCancelsSubsystemHandshake(t *testing.T) {
	root := t.TempDir()
	server := newSFTPTestServer(t, root)
	gate := make(chan struct{})
	server.mu.Lock()
	server.subsystemGate = gate
	server.mu.Unlock()
	t.Cleanup(func() { close(gate) })
	client := dialTestClient(t, server)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		fs, err := NewWithOptionsContext(ctx, client, Options{})
		if fs != nil {
			_ = fs.Close()
		}
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled open error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SFTP subsystem open ignored context cancellation")
	}
}

func TestSFTPAbortUnblocksStalledRequest(t *testing.T) {
	server := newStalledSFTPTestServer(t)
	client := dialClientAddress(t, server.ln.Addr().String(), server.signer.PublicKey())
	fs, err := New(client)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	done := make(chan error, 1)
	go func() {
		_, err := fs.Lstat("/blocked")
		done <- err
	}()
	select {
	case <-server.requestSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled server did not receive the SFTP request")
	}
	start := time.Now()
	fs.Abort()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("aborted SFTP request succeeded")
		}
		if time.Since(start) > time.Second {
			t.Fatalf("Abort took %s to unblock the request", time.Since(start))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SFTP Abort did not unblock the stalled request")
	}
}

type stalledSFTPTestServer struct {
	ln          net.Listener
	signer      ssh.Signer
	requestSeen chan struct{}
	release     chan struct{}
}

func newStalledSFTPTestServer(t *testing.T) *stalledSFTPTestServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if c.User() == "deploy" && string(pass) == "secret" {
			return nil, nil
		}
		return nil, errors.New("bad credentials")
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &stalledSFTPTestServer{ln: ln, signer: signer, requestSeen: make(chan struct{}, 1), release: make(chan struct{})}
	t.Cleanup(func() {
		_ = ln.Close()
		close(server.release)
	})
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go server.handle(t, nc, cfg)
		}
	}()
	return server
}

func (s *stalledSFTPTestServer) handle(t *testing.T, nc net.Conn, cfg *ssh.ServerConfig) {
	defer nc.Close()
	conn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			_ = nch.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, creqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go s.session(ch, creqs)
	}
}

func (s *stalledSFTPTestServer) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		if req.Type != "subsystem" {
			_ = req.Reply(false, nil)
			continue
		}
		var p struct{ Name string }
		if err := ssh.Unmarshal(req.Payload, &p); err != nil || p.Name != "sftp" {
			_ = req.Reply(false, nil)
			continue
		}
		_ = req.Reply(true, nil)
		s.rawSFTP(ch)
		return
	}
}

func (s *stalledSFTPTestServer) rawSFTP(ch ssh.Channel) {
	reader := bufio.NewReader(ch)
	body, err := readSFTPPacket(reader)
	if err != nil || len(body) == 0 || body[0] != 1 {
		return
	}
	version := make([]byte, 9)
	binary.BigEndian.PutUint32(version[:4], 5)
	version[4] = 2
	binary.BigEndian.PutUint32(version[5:], 3)
	if _, err := ch.Write(version); err != nil {
		return
	}
	for {
		body, err := readSFTPPacket(reader)
		if err != nil {
			return
		}
		if len(body) > 0 && body[0] == 7 {
			select {
			case s.requestSeen <- struct{}{}:
			default:
			}
			<-s.release
			return
		}
	}
}

func readSFTPPacket(r io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > 1<<20 {
		return nil, errors.New("invalid SFTP packet length")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}
