package login

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const LoginShapePoolCap = 1000

// LoginShapeToken is a single set of Shape headers captured from the
// username_validations intercept on the Target login page.
type LoginShapeToken struct {
	ShapeHeaders map[string]string
	UserAgent    string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	WorkerID     int
	ProxyHost    string // IP-only, for logging
	ProxyFull    string // full "ip:port" or "ip:port:user:pass" — use for actual requests
}

// LoginShapePool is a global, capacity-capped pool of individual login-context
// Shape tokens. request_login.go drains 3 at a time instead of calling CC.
type LoginShapePool struct {
	mu      sync.Mutex
	cond    *sync.Cond
	tokens  []*LoginShapeToken
	cap     int
	dropped int // count of expired tokens pruned
}

// NewLoginShapePool creates a pool with the configured capacity ceiling.
func NewLoginShapePool() *LoginShapePool {
	p := &LoginShapePool{cap: LoginShapePoolCap}
	p.cond = sync.NewCond(&p.mu)
	return p
}

// Add inserts a token into the pool if it is not expired and the pool is not full.
// Returns true if accepted.
func (p *LoginShapePool) Add(t *LoginShapeToken) bool {
	if t == nil || time.Now().After(t.ExpiresAt) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.tokens) >= p.cap {
		return false
	}
	p.tokens = append(p.tokens, t)
	p.cond.Signal()
	return true
}

// DrainN removes and returns exactly n non-expired tokens, blocking until
// they are available or ctx is cancelled.
func (p *LoginShapePool) DrainN(ctx context.Context, n int) ([]*LoginShapeToken, error) {
	// Poll via the cond variable, but also honour context cancellation.
	done := ctx.Done()
	for {
		p.mu.Lock()
		p.pruneExpiredLocked()
		if len(p.tokens) >= n {
			out := make([]*LoginShapeToken, n)
			copy(out, p.tokens[:n])
			p.tokens = p.tokens[n:]
			p.mu.Unlock()
			return out, nil
		}
		// Not enough yet — wait for a signal or ctx cancel.
		p.mu.Unlock()

		select {
		case <-done:
			return nil, fmt.Errorf("login shape pool: context cancelled while waiting for %d tokens", n)
		default:
		}

		// sleep briefly then retry (cond.Wait would deadlock on ctx cancel)
		select {
		case <-done:
			return nil, fmt.Errorf("login shape pool: context cancelled while waiting for %d tokens", n)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Len returns the number of non-expired tokens currently in the pool.
func (p *LoginShapePool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneExpiredLocked()
	return len(p.tokens)
}

// pruneExpiredLocked removes expired tokens. Must be called with p.mu held.
func (p *LoginShapePool) pruneExpiredLocked() {
	now := time.Now()
	kept := p.tokens[:0]
	for _, t := range p.tokens {
		if now.Before(t.ExpiresAt) {
			kept = append(kept, t)
		} else {
			p.dropped++
		}
	}
	p.tokens = kept
}
