package cache

import (
	"GoMusic/misc/models"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/redis/go-redis/v9"
	"io"
	"net"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRedisMetadataIntegration(t *testing.T) {
	addr := os.Getenv("GOMUSIC_INTEGRATION_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GOMUSIC_INTEGRATION_REDIS_ADDR for an isolated Redis")
	}
	ctx := context.Background()
	store, err := Open(ctx, addr, os.Getenv("GOMUSIC_INTEGRATION_REDIS_PASSWORD"), 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	provider := fmt.Sprintf("test-%d", time.Now().UnixNano())
	defer store.client.Del(ctx, key(provider, "1"), key(provider, "2"))
	track := models.Track{ID: "1", Title: "A - B【Live】", Artists: []string{"Artist - Name", "Other"}}
	if err = store.Put(ctx, provider, []models.Track{track}); err != nil {
		t.Fatal(err)
	}
	values, err := store.Get(ctx, provider, []string{"1", "2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 || !reflect.DeepEqual(values["1"], track) {
		t.Fatalf("metadata damaged: %#v", values)
	}
	ttl := store.client.PTTL(ctx, key(provider, "1")).Val()
	if ttl <= 0 || ttl > time.Minute {
		t.Fatalf("missing expiration: %v", ttl)
	}
	store.client.Set(ctx, key(provider, "2"), "broken JSON", time.Minute)
	values, err = store.Get(ctx, provider, []string{"2"})
	if err != nil || len(values) != 0 {
		t.Fatal("corrupt cache was accepted")
	}
	store.client.PExpire(ctx, key(provider, "1"), time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	values, err = store.Get(ctx, provider, []string{"1"})
	if err != nil || len(values) != 0 {
		t.Fatal("expired cache was accepted")
	}
	store.Close()
	if _, err = store.Get(ctx, provider, []string{"1"}); err == nil {
		t.Fatal("connection failure hidden")
	}
}

func TestResolveKey(t *testing.T) {
	raw := "https://y.qq.com/short/abc123"
	sum := sha256.Sum256([]byte(raw))
	want := "gomusic:v2:resolve:" + hex.EncodeToString(sum[:])
	if got := resolveKey(raw); got != want {
		t.Fatalf("resolveKey() = %q, want %q", got, want)
	}
	if resolveKey(raw) == resolveKey(raw+"x") {
		t.Fatal("resolveKey produced collision for different inputs")
	}
}

// fakeRESPServer implements the minimal GET/SET/PING RESP2 protocol needed for unit tests.
type fakeRESPServer struct {
	ln     net.Listener
	mu     sync.Mutex
	data   map[string]string
	lastPX time.Duration
	getErr string
	wg     sync.WaitGroup
}

func newFakeRESPServer(t *testing.T) *fakeRESPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeRESPServer{ln: ln, data: map[string]string{}}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func(c net.Conn) {
				defer s.wg.Done()
				defer c.Close()
				s.serve(c)
			}(conn)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		s.wg.Wait()
	})
	return s
}

func readRESPCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("unexpected RESP prefix: %q", line)
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, n)
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		length, err := strconv.Atoi(strings.TrimPrefix(hdr, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, length+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args[i] = string(buf[:length])
	}
	return args, nil
}

func (s *fakeRESPServer) serve(conn net.Conn) {
	r := bufio.NewReader(conn)
	for {
		args, err := readRESPCommand(r)
		if err != nil || len(args) == 0 {
			return
		}
		switch strings.ToUpper(args[0]) {
		case "HELLO":
			fmt.Fprint(conn, "-ERR unknown command HELLO\r\n")
		case "PING":
			fmt.Fprint(conn, "+PONG\r\n")
		case "GET":
			s.mu.Lock()
			errMsg := s.getErr
			val, ok := s.data[args[1]]
			s.mu.Unlock()
			if errMsg != "" {
				fmt.Fprintf(conn, "-ERR %s\r\n", errMsg)
			} else if !ok {
				fmt.Fprint(conn, "$-1\r\n")
			} else {
				fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(val), val)
			}
		case "SET":
			s.mu.Lock()
			s.data[args[1]] = args[2]
			for i := 3; i+1 < len(args); i++ {
				if strings.EqualFold(args[i], "EX") {
					if sec, err := strconv.ParseInt(args[i+1], 10, 64); err == nil {
						s.lastPX = time.Duration(sec) * time.Second
					}
				} else if strings.EqualFold(args[i], "PX") {
					if ms, err := strconv.ParseInt(args[i+1], 10, 64); err == nil {
						s.lastPX = time.Duration(ms) * time.Millisecond
					}
				}
			}
			s.mu.Unlock()
			fmt.Fprint(conn, "+OK\r\n")
		default:
			fmt.Fprint(conn, "+OK\r\n")
		}
	}
}

func TestResolveCacheUnit(t *testing.T) {
	srv := newFakeRESPServer(t)
	client := redis.NewClient(&redis.Options{
		Addr:                  srv.ln.Addr().String(),
		Protocol:              2,
		DialTimeout:           time.Second,
		ReadTimeout:           time.Second,
		WriteTimeout:          time.Second,
		MaxRetries:            -1,
		ContextTimeoutEnabled: true,
	})
	store := &Store{client: client, ttl: time.Minute}
	defer store.Close()

	ctx := context.Background()
	raw := "https://163cn.tv/short1"
	target := "https://music.163.com/playlist?id=12345"

	// No-op guards.
	if val, ok, err := store.GetResolve(ctx, ""); err != nil || ok || val != "" {
		t.Fatalf("empty GetResolve = (%q, %v, %v), want (\"\", false, nil)", val, ok, err)
	}
	if err := store.PutResolve(ctx, "", target, time.Minute); err != nil {
		t.Fatalf("empty rawURL PutResolve error: %v", err)
	}
	if err := store.PutResolve(ctx, raw, "", time.Minute); err != nil {
		t.Fatalf("empty targetURL PutResolve error: %v", err)
	}
	if err := store.PutResolve(ctx, raw, target, 0); err != nil {
		t.Fatalf("zero ttl PutResolve error: %v", err)
	}
	if err := store.PutResolve(ctx, raw, target, -time.Second); err != nil {
		t.Fatalf("negative ttl PutResolve error: %v", err)
	}

	// Cache miss returns ("", false, nil).
	if val, ok, err := store.GetResolve(ctx, raw); err != nil || ok || val != "" {
		t.Fatalf("miss GetResolve = (%q, %v, %v), want (\"\", false, nil)", val, ok, err)
	}

	// Put + Get round-trip uses hashed key and TTL.
	if err := store.PutResolve(ctx, raw, target, 10*time.Minute); err != nil {
		t.Fatalf("PutResolve error: %v", err)
	}
	srv.mu.Lock()
	_, stored := srv.data[resolveKey(raw)]
	px := srv.lastPX
	srv.mu.Unlock()
	if !stored || px != 10*time.Minute {
		t.Fatalf("stored=%v px=%v, want true and 10m", stored, px)
	}
	got, ok, err := store.GetResolve(ctx, raw)
	if err != nil || !ok || got != target {
		t.Fatalf("hit GetResolve = (%q, %v, %v), want (%q, true, nil)", got, ok, err, target)
	}

	// Non-Nil Redis error is propagated directly.
	srv.mu.Lock()
	srv.getErr = "boom"
	srv.mu.Unlock()
	if val, ok, err := store.GetResolve(ctx, raw); err == nil || ok || val != "" {
		t.Fatalf("error GetResolve = (%q, %v, %v), want error", val, ok, err)
	}

	// Closed store returns error.
	_ = store.Close()
	if _, _, err := store.GetResolve(ctx, raw); err == nil {
		t.Fatal("expected error from closed store GetResolve")
	}
}
