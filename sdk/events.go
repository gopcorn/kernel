// sdk/events.go: handling an event once, however often it is delivered.
package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// Events are delivered at least once, so an event handler may run more than
// once for the same event: after a crash between delivery and the mark that
// says "sent", or when a second subscriber fails and the event is delivered
// again. A handler that credits a balance would then credit it twice. Once
// makes a handler safe against that.

// EventKey names an event, so that a repeat of it can be recognised. Use an
// identifier the publisher put in the payload, such as a deposit ID. It must
// be the same for every delivery of one event, and different for two events
// that should both be handled.
type EventKey func(e Event) (string, error)

// PayloadKey names an event by its topic and payload. Use it only when two
// events with the same payload are the same event.
func PayloadKey(e Event) (string, error) {
	sum := sha256.Sum256(append([]byte(e.Topic+"\x00"), e.Payload...))
	return hex.EncodeToString(sum[:]), nil
}

// TxEventHandler is an event handler that does its writes in tx, so that they
// commit together with the mark that the event was handled.
type TxEventHandler func(ctx context.Context, tx Tx, e Event) error

// Once turns h into an EventHandler that handles each event once. In one
// transaction of store it checks whether key(e) was handled before; if not, it
// runs h with the transaction and writes the mark. The writes of h and the mark
// commit together or not at all, so a crash cannot leave the writes without the
// mark, or the mark without the writes. When h fails, nothing is kept and the
// event is tried again.
//
// The marks stay in the store under "event-once/". Delete old ones when the
// publisher can no longer repeat an event.
func Once(store Store, key EventKey, h TxEventHandler) EventHandler {
	return func(ctx context.Context, e Event) error {
		id, err := key(e)
		if err != nil {
			return fmt.Errorf("event key: %w", err)
		}
		if id == "" {
			return errors.New("event key: empty")
		}
		mark := "event-once/" + e.Topic + "/" + id
		return store.InTx(ctx, func(tx Tx) error {
			if _, err := tx.Get(ctx, mark); err == nil {
				return nil // handled before
			} else if !errors.Is(err, ErrNotFound) {
				return err
			}
			if err := h(ctx, tx, e); err != nil {
				return err
			}
			return tx.Put(ctx, mark, []byte("1"))
		})
	}
}
