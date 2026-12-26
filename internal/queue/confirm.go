package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// A dispatch is a plain NATS message: a node that is not connected never sees
// it, and nobody is told. So the node asks for the run before it starts:
//
//	gateway -> node     the dispatch, with a reply subject
//	node    -> gateway  {"claim":true} or {"refuse":"draining"}
//	gateway -> node     "go" or "no"
//
// The gateway decides once per dispatch. When it stops waiting the answer is
// "no", so a dispatch that arrives late, after the run went elsewhere, does not
// start it a second time. The node repeats its question until it is answered.

const (
	confirmWait = 5 * time.Second
	// confirmKeep is how long questions are still answered. It must not be
	// shorter than CLAIM_FOR_MS in node-daemon/dispatch_claim.mjs.
	confirmKeep = time.Hour
)

// ErrNodeUnreachable means the node did not take the run. It is not running.
var ErrNodeUnreachable = errors.New("node did not take the run")

type confirmation struct {
	decided bool
	granted bool
	result  chan error // one value, once decided
}

// confirmations answers nodes that ask for their run.
type confirmations struct {
	prefix string
	wait   time.Duration

	mu   sync.Mutex
	seq  int
	open map[string]*confirmation // by reply subject
}

func newConfirmations(nc *nats.Conn) (*confirmations, error) {
	c := &confirmations{prefix: nats.NewInbox() + ".", wait: confirmWait, open: map[string]*confirmation{}}
	_, err := nc.Subscribe(c.prefix+"*", c.answer)
	return c, err
}

func (c *confirmations) expect() (string, *confirmation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	reply, conf := c.prefix+strconv.Itoa(c.seq), &confirmation{result: make(chan error, 1)}
	c.open[reply] = conf
	time.AfterFunc(confirmKeep, func() {
		c.mu.Lock()
		delete(c.open, reply)
		c.mu.Unlock()
	})
	return reply, conf
}

// decide settles conf unless it is settled, and reports whether the run was
// granted. A nil reason grants it.
func (c *confirmations) decide(conf *confirmation, reason error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !conf.decided {
		conf.decided, conf.granted = true, reason == nil
		conf.result <- reason
	}
	return conf.granted
}

func (c *confirmations) answer(msg *nats.Msg) {
	var q struct {
		Claim  bool   `json:"claim"`
		Refuse string `json:"refuse"`
	}
	// The run event stream also stores dispatches, and acknowledges here.
	if json.Unmarshal(msg.Data, &q) != nil || (!q.Claim && q.Refuse == "") {
		return
	}
	c.mu.Lock()
	conf := c.open[msg.Subject]
	c.mu.Unlock()
	if conf == nil {
		return
	}
	if q.Refuse != "" {
		c.decide(conf, fmt.Errorf("%w: it is %.40q", ErrNodeUnreachable, q.Refuse))
		return
	}
	answer := "no"
	if c.decide(conf, nil) {
		answer = "go"
	}
	if err := msg.Respond([]byte(answer)); err != nil {
		log.Printf("queue: answering a node: %v", err)
	}
}

func (c *confirmations) await(ctx context.Context, conf *confirmation) error {
	timer := time.NewTimer(c.wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		c.decide(conf, fmt.Errorf("%w: no answer in %s", ErrNodeUnreachable, c.wait))
	case <-ctx.Done():
		c.decide(conf, fmt.Errorf("%w: %w", ErrNodeUnreachable, ctx.Err()))
	case err := <-conf.result:
		return err
	}
	// The node may have asked at the last moment; what was decided counts.
	return <-conf.result
}
