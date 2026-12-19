package detector

import (
	"fmt"
	"log"
	"sync"
)

// Detector manages a collection of registered triggers and runs them against message context.
type Detector struct {
	proxyHiring      *ProxyHiringMatcher
	triggers         []Trigger
	fallbackTriggers []Trigger
	mu               sync.RWMutex
}

// NewDetector constructs a new Detector initialized with the provided triggers.
func NewDetector(triggers ...Trigger) *Detector {
	d := &Detector{
		triggers: make([]Trigger, 0),
	}
	for _, t := range triggers {
		if t != nil {
			d.triggers = append(d.triggers, t)
		}
	}
	return d
}

// SetProxyHiringMatcher configures the separately evaluated message-burst rule.
func (d *Detector) SetProxyHiringMatcher(matcher *ProxyHiringMatcher) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.proxyHiring = matcher
}

func (d *Detector) ProxyHiringMatcher() *ProxyHiringMatcher {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.proxyHiring
}

// RegisterTrigger registers a new Trigger into the detector pipeline.
func (d *Detector) RegisterTrigger(t Trigger) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t != nil {
		d.triggers = append(d.triggers, t)
	}
}

// RegisterFallbackTrigger registers a fallback Trigger evaluated only when primary triggers do not fire.
func (d *Detector) RegisterFallbackTrigger(t Trigger) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t != nil {
		d.fallbackTriggers = append(d.fallbackTriggers, t)
	}
}

// Triggers returns a copy of all currently registered triggers.
func (d *Detector) Triggers() []Trigger {
	d.mu.RLock()
	defer d.mu.RUnlock()
	tCopy := make([]Trigger, len(d.triggers))
	copy(tCopy, d.triggers)
	return tCopy
}

// Evaluate runs all enabled primary triggers against the context and returns all triggered results.
func (d *Detector) Evaluate(ctx *TriggerContext) ([]*TriggerResult, error) {
	d.mu.RLock()
	triggers := make([]Trigger, len(d.triggers))
	copy(triggers, d.triggers)
	d.mu.RUnlock()
	return evaluateTriggerList(triggers, ctx)
}

// EvaluateFallback runs all enabled fallback triggers against the context.
func (d *Detector) EvaluateFallback(ctx *TriggerContext) ([]*TriggerResult, error) {
	d.mu.RLock()
	triggers := make([]Trigger, len(d.fallbackTriggers))
	copy(triggers, d.fallbackTriggers)
	d.mu.RUnlock()
	return evaluateTriggerList(triggers, ctx)
}

func evaluateTriggerList(triggers []Trigger, ctx *TriggerContext) ([]*TriggerResult, error) {
	var results []*TriggerResult
	for _, t := range triggers {
		if !t.IsEnabled() {
			continue
		}
		res, err := t.Evaluate(ctx)
		if err != nil {
			return nil, fmt.Errorf("trigger %s failed evaluation: %w", t.ID(), err)
		}
		if res != nil && res.Triggered {
			if res.TriggerID == "" {
				res.TriggerID = t.ID()
			}
			results = append(results, res)
		} else if res != nil && res.Reason != "" {
			log.Printf("[Detector] %s", res.Reason)
		}
	}
	return results, nil
}
