// Package natsconn opens the gateway's NATS connections.
package natsconn

import (
	"log"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// failureEvery limits how often a connection that keeps failing is logged.
const failureEvery = time.Minute

// Connect returns a connection that is kept up for as long as the gateway runs.
// NATS need not be there yet: until it is, subscriptions wait and published
// messages are buffered, as they are during an outage. Only a bad URL is an
// error. name tells the connections apart in the log and in NATS itself.
//
// A refused login is retried too, so that correcting the password on the server
// is enough.
func Connect(url, name string) (*nats.Conn, error) {
	l := &connLog{name: name}
	nc, err := nats.Connect(url,
		nats.Name("aegis-gateway "+name),
		nats.RetryOnFailedConnect(true),
		nats.IgnoreAuthErrorAbort(),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
		nats.ConnectHandler(func(*nats.Conn) { l.up() }),
		nats.ReconnectHandler(func(*nats.Conn) { l.up() }),
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			if !nc.IsClosed() {
				l.failed(err)
			}
		}),
		nats.ReconnectErrHandler(func(_ *nats.Conn, err error) { l.failed(err) }),
	)
	if err != nil {
		return nil, err
	}
	if !nc.IsConnected() {
		l.failed(nc.LastError())
	}
	return nc, nil
}

type connLog struct {
	name string

	mu     sync.Mutex
	down   bool
	logged time.Time
}

func (l *connLog) up() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.down {
		log.Printf("nats: %s: connected", l.name)
	}
	l.down, l.logged = false, time.Time{}
}

func (l *connLog) failed(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.down = true
	if time.Since(l.logged) < failureEvery {
		return
	}
	l.logged = time.Now()
	if err == nil {
		err = nats.ErrNoServers
	}
	log.Printf("nats: %s: not connected, trying again: %v", l.name, err)
}
