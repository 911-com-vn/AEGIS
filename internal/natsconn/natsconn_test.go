package natsconn

import (
	"net"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

func startServer(t *testing.T, port int, password string) *server.Server {
	t.Helper()
	srv, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: port, Username: "aegis", Password: password, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	if !srv.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	return srv
}

func TestConnectWaitsForNATS(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().(*net.TCPAddr)
	_ = l.Close()

	nc, err := Connect("nats://aegis:right@"+addr.String(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	got := make(chan string, 1)
	if _, err := nc.Subscribe("early", func(m *nats.Msg) { got <- string(m.Data) }); err != nil {
		t.Fatal(err)
	}
	if err := nc.Publish("early", []byte("kept")); err != nil {
		t.Fatal(err)
	}

	// Refused logins do not end it either; the client's default is two.
	srv := startServer(t, addr.Port, "wrong")
	time.Sleep(7 * time.Second)
	if nc.IsClosed() {
		t.Fatal("gave up on a refused login")
	}
	srv.Shutdown()
	srv.WaitForShutdown()
	startServer(t, addr.Port, "right")

	select {
	case m := <-got:
		if m != "kept" {
			t.Fatalf("got %q", m)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("not connected after NATS started")
	}
}

func TestConnectRejectsABadURL(t *testing.T) {
	if nc, err := Connect("nats://bad host:port", "test"); err == nil {
		nc.Close()
		t.Fatal("no error")
	}
}
