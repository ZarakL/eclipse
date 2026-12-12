package worker

import (
	"fmt"
	"sync"
	"sync/atomic"

	"eclipse-gui/internal/logger"
)

// ATCSimConfig is the shared simulation configuration. A pointer is distributed
// to every checkout worker at task-start time so toggling Enabled immediately
// affects all in-flight tasks without requiring a task restart.
type ATCSimConfig struct {
	Enabled         bool `json:"enabled"`
	DCOPhase1Count  int  `json:"dco_phase1_count"`  // per-proxy DCO exhaustions before shape block
	ShapeBlockCount int  `json:"shape_block_count"` // AUTH_DENIED injections
	DCOPhase2Count  int  `json:"dco_phase2_count"`  // per-proxy DCO exhaustions after shape block

	totalInjected int32 // accessed via atomic ops only
}

func (c *ATCSimConfig) addInjected()      { atomic.AddInt32(&c.totalInjected, 1) }
func (c *ATCSimConfig) TotalInjected() int { return int(atomic.LoadInt32(&c.totalInjected)) }
func (c *ATCSimConfig) ResetInjected()    { atomic.StoreInt32(&c.totalInjected, 0) }

// ATCSim is per-task interceptor state. It tracks how many ATC calls this task
// has made and injects synthetic errors according to the live ATCSimConfig.
// A nil ATCSim is a no-op — all callers must handle the nil case.
type ATCSim struct {
	mu     sync.Mutex
	calls  int
	config *ATCSimConfig // live pointer — Enabled is checked on every call
}

func newATCSim(config *ATCSimConfig) *ATCSim {
	return &ATCSim{config: config}
}

// intercept is called at the top of doWithDCORetryTLS before any real HTTP request.
// Returns a synthetic error to short-circuit the call, or nil to let the real
// request proceed. The injected error strings exactly match what the addToCart
// retry logic checks via strings.Contains:
//   "DCO rate limited"  → outer loop breaks to rotate proxy (no cookie burn)
//   "AUTH_DENIED"       → shapeBlockBreak = true → proxy+cookie rotation
func (s *ATCSim) intercept(email, label string) error {
	if s == nil || s.config == nil || !s.config.Enabled {
		return nil
	}

	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()

	phase1End := s.config.DCOPhase1Count
	blockEnd := phase1End + s.config.ShapeBlockCount
	phase2End := blockEnd + s.config.DCOPhase2Count

	var syntheticErr error
	var phaseLabel string

	switch {
	case call <= phase1End:
		syntheticErr = fmt.Errorf("DCO rate limited after 500 attempts on %s [SIM]", label)
		phaseLabel = fmt.Sprintf("DCO-phase1 %d/%d", call, phase1End)

	case call <= blockEnd:
		syntheticErr = fmt.Errorf("AUTH_DENIED simulated shape block [SIM]")
		phaseLabel = fmt.Sprintf("SHAPE-BLOCK %d/%d", call-phase1End, s.config.ShapeBlockCount)

	case call <= phase2End:
		syntheticErr = fmt.Errorf("DCO rate limited after 500 attempts on %s [SIM]", label)
		phaseLabel = fmt.Sprintf("DCO-phase2 %d/%d", call-blockEnd, s.config.DCOPhase2Count)

	default:
		// All injection phases exhausted — real request proceeds
		phaseLabel = fmt.Sprintf("PASSTHROUGH call#%d (all sim phases complete)", call)
	}

	if syntheticErr != nil {
		s.config.addInjected()
		msg := fmt.Sprintf("[SIM-ATC] [%s] call #%d → INJECT %s | label=%s", email, call, phaseLabel, label)
		logger.LogEvent("%s", msg)
		fmt.Println(msg)
	} else {
		msg := fmt.Sprintf("[SIM-ATC] [%s] call #%d → %s — real Target request firing", email, call, phaseLabel)
		logger.LogEvent("%s", msg)
		fmt.Println(msg)
	}

	return syntheticErr
}
