package stream

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// liveKeep is how long a run that reports nothing keeps its events in
	// Redis. Every event renews it.
	liveKeep = 6 * time.Hour
	// endedKeep is how long a finished run can still be read back.
	endedKeep = 10 * time.Minute

	redisTimeout = time.Second
	positionKey  = "aegis:run-events:position"
)

// redisLog keeps the recent events of each run in a Redis Stream that every
// gateway writes to and reads from. The ID of an entry is "<index>-0"; the index
// is the SSE id.
type redisLog struct {
	rdb  *redis.Client
	keep int
}

// appendScript stores one event and returns its index, or 0 if it is not to be
// stored. Every gateway gets every event in the same order and offers it, so
// whoever is first stores it and the order is kept.
//
// The index is the node's own seq unless that would not grow, so it hardly
// differs from the ids a gateway gives out on its own while Redis is away.
//
// KEYS: entries, state, event ids, position in the NATS stream
// ARGV: event id, NATS stream, sequence in it, seq, floor, type, data, 1 if the
// run ends, entries kept, ms kept, ms kept after the end
var appendScript = redis.NewScript(`
local src = tonumber(ARGV[3])
if src > 0 then
  local at = redis.call('HMGET', KEYS[4], 'stream', 'seq')
  if at[1] ~= ARGV[2] or tonumber(at[2]) < src then
    redis.call('HSET', KEYS[4], 'stream', ARGV[2], 'seq', ARGV[3])
  end
end
if ARGV[1] ~= '' then
  local known = redis.call('ZSCORE', KEYS[3], ARGV[1])
  if known then return tonumber(known) end
end
local st = redis.call('HMGET', KEYS[2], 'last', 'stream', 'seq', 'ended')
if st[4] then return 0 end
if src > 0 and st[2] == ARGV[2] and src <= tonumber(st[3]) then return 0 end
local index = math.max(tonumber(st[1] or 0) + 1, tonumber(ARGV[4]), tonumber(ARGV[5]) + 1)
local id = string.format('%.0f', index)
redis.call('XADD', KEYS[1], 'MAXLEN', ARGV[9], id .. '-0', 'id', ARGV[1], 'type', ARGV[6], 'data', ARGV[7], 'end', ARGV[8])
redis.call('HSET', KEYS[2], 'last', id)
if src > 0 then redis.call('HSET', KEYS[2], 'stream', ARGV[2], 'seq', ARGV[3]) end
if ARGV[1] ~= '' then
  redis.call('ZADD', KEYS[3], index, ARGV[1])
  redis.call('ZREMRANGEBYRANK', KEYS[3], 0, -2 * tonumber(ARGV[9]) - 1)
end
local keep = ARGV[10]
if ARGV[8] == '1' then
  redis.call('HSET', KEYS[2], 'ended', 1)
  keep = ARGV[11]
end
for i = 1, 3 do redis.call('PEXPIRE', KEYS[i], keep) end
return index
`)

// newRedisLog takes "host:port" or a redis:// URL. It does not connect yet.
func newRedisLog(addr string, keep int) (*redisLog, error) {
	opts := &redis.Options{Addr: addr}
	if strings.Contains(addr, "://") {
		parsed, err := redis.ParseURL(addr)
		if err != nil {
			return nil, fmt.Errorf("run events: redis address: %w", err)
		}
		opts = parsed
	}
	opts.DialTimeout, opts.ReadTimeout, opts.WriteTimeout = redisTimeout, redisTimeout, redisTimeout
	opts.MaxRetries = 1
	return &redisLog{rdb: redis.NewClient(opts), keep: keep}, nil
}

func entriesKey(runID string) string { return "aegis:run-events:{" + runID + "}" }

func (l *redisLog) append(ctx context.Context, ev Event, floor int) (int, error) {
	key, end := entriesKey(ev.RunID), 0
	if ev.End {
		end = 1
	}
	return appendScript.Run(ctx, l.rdb, []string{key, key + ":state", key + ":ids", positionKey},
		ev.ID, ev.Source, ev.SourceSeq, ev.Seq, floor, ev.Type, ev.Data, end,
		l.keep, liveKeep.Milliseconds(), endedKeep.Milliseconds()).Int()
}

// read returns the kept events of a run whose index is above after.
func (l *redisLog) read(ctx context.Context, runID string, after int) ([]Event, error) {
	msgs, err := l.rdb.XRange(ctx, entriesKey(runID), "("+strconv.Itoa(after)+"-0", "+").Result()
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(msgs))
	for _, m := range msgs {
		index, _ := strconv.Atoi(strings.TrimSuffix(m.ID, "-0"))
		ev := Event{RunID: runID, Seq: index}
		ev.ID, _ = m.Values["id"].(string)
		ev.Type, _ = m.Values["type"].(string)
		ev.End = m.Values["end"] == "1"
		data, _ := m.Values["data"].(string)
		ev.Data = []byte(data)
		out = append(out, ev)
	}
	return out, nil
}

// position returns how far source has been stored, 0 if that is not known.
func (l *redisLog) position(ctx context.Context, source string) (uint64, error) {
	at, err := l.rdb.HGetAll(ctx, positionKey).Result()
	if err != nil || at["stream"] != source {
		return 0, err
	}
	return strconv.ParseUint(at["seq"], 10, 64)
}
