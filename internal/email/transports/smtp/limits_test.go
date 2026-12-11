package smtp

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
)

// blockingSender holds every send until release is closed, so a test can keep
// a parsing slot occupied.
type blockingSender struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingSender) SendEmail(
	_ context.Context, _ string, _ *panmailv1.SendEmailRequest,
) (*panmailv1.SendEmailResponse, error) {
	b.entered <- struct{}{}
	<-b.release
	return &panmailv1.SendEmailResponse{MessageId: "msg-1"}, nil
}

func startLimitedServer(t *testing.T, cfg Config, sender Sender, dataWait time.Duration) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	cfg.Addr = listener.Addr().String()
	cfg.Domain = "test"
	cfg.AllowInsecureAuth = true
	srv, err := NewServer(cfg, &stubVerifier{}, sender, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if dataWait > 0 {
		srv.dataWait = dataWait
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(listener)
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-done
	})
	return listener.Addr().String()
}

func TestAMessageOverTheParsingCapIsDeferred(t *testing.T) {
	sender := &blockingSender{entered: make(chan struct{}, 1), release: make(chan struct{})}
	addr := startLimitedServer(t, Config{MaxConcurrentData: 1}, sender, 100*time.Millisecond)
	body := "From: app@example.com\nTo: user@example.net\nSubject: x\n\nhi\n"

	first := make(chan error, 1)
	go func() {
		first <- submit(t, addr, testProvider, testAPIKey, "app@example.com",
			[]string{"user@example.net"}, body)
	}()
	select {
	case <-sender.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first message never reached the sender")
	}

	err := submit(t, addr, testProvider, testAPIKey, "app@example.com",
		[]string{"user@example.net"}, body)
	if err == nil {
		t.Fatal("second message was accepted while the only slot was held")
	}
	assertReplyCode(t, err, codeTemporaryFailure)

	close(sender.release)
	if err := <-first; err != nil {
		t.Fatalf("first message: %v", err)
	}

	// The slot came back: a third message goes through.
	go func() { <-sender.entered }()
	if err := submit(t, addr, testProvider, testAPIKey, "app@example.com",
		[]string{"user@example.net"}, body); err != nil {
		t.Fatalf("third message after the slot was released: %v", err)
	}
}

func TestAConnectionOverTheCapWaitsForOneToClose(t *testing.T) {
	addr := startLimitedServer(t, Config{MaxConnections: 1}, &stubSender{}, 0)

	firstConn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if _, err := bufio.NewReader(firstConn).ReadString('\n'); err != nil {
		t.Fatalf("first greeting: %v", err)
	}

	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = second.Close() }()
	reader := bufio.NewReader(second)
	_ = second.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if line, err := reader.ReadString('\n'); err == nil {
		t.Fatalf("second connection was greeted while the cap was full: %q", line)
	}

	_ = firstConn.Close()
	_ = second.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("second connection was not greeted after the first closed: %v", err)
	}
	if !strings.HasPrefix(line, "220") {
		t.Fatalf("greeting = %q, want 220", line)
	}
}
