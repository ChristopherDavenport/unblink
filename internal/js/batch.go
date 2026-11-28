package js

import (
	"context"
	"sync"
	"time"

	"github.com/dop251/goja"
)

// batchStepBudget bounds the settle after each action of a batch except the
// last. A single-page app re-renders after input (a field appears, a button
// enables), so the next action must not run until the page has reacted; the
// settle's own tiers (ADR 0004) close it within milliseconds on an idle page,
// and this cap keeps a page that never goes quiet from holding every step for
// the full render budget.
const batchStepBudget = time.Second

// StepResult is the outcome of one action of a batch.
type StepResult struct {
	Matched   bool   // the selector resolved (or, without one, an element had focus)
	Err       string // why the action could not run; nothing was dispatched
	Navigated bool   // the action requested a cross-document navigation
}

// BatchResult reports a DispatchBatch: one StepResult per action attempted, in
// order. The batch stops at the first action that does not match or cannot
// run, and after the first that requests a navigation, so Steps may be shorter
// than the actions passed.
type BatchResult struct {
	Steps   []StepResult
	WaitMet bool // cond held before the final settle ended (only when every action ran)
	Errors  []string
	// Dialogs/DialogsDropped are as on DispatchResult, for the whole batch.
	Dialogs        []Dialog
	DialogsDropped int
}

// DispatchBatch performs actions in order as one operation on the live runtime:
// each action is followed by a settle (batchStepBudget; the last gets the full
// budget, waitTimeout overriding it, and holds for cond when the batch got that
// far), so the page's reaction to one action is in place before the next. The
// actions' own wait fields are ignored.
func (c *Context) DispatchBatch(ctx context.Context, actions []Action, cond *WaitCondition, waitTimeout time.Duration) (BatchResult, error) {
	if len(actions) == 0 {
		return BatchResult{}, nil
	}
	acts := append([]Action(nil), actions...)
	step := min(batchStepBudget, c.timeout)
	final := c.budget(waitTimeout)
	total := time.Duration(len(acts)-1)*step + final

	// steps is written on the loop and read here; run can return early (the
	// runtime was stopped, the context ended) while the loop is still writing.
	var mu sync.Mutex
	var steps []StepResult
	record := func(r StepResult) {
		mu.Lock()
		steps = append(steps, r)
		mu.Unlock()
	}
	markNavigated := func() {
		mu.Lock()
		steps[len(steps)-1].Navigated = true
		mu.Unlock()
	}
	var st settleStats
	var before int
	err := c.runJob(ctx, total, func(vm *goja.Runtime, done func()) {
		b := c.bridge
		b.resetTransportBudget() // one agent call: one download budget, as for Dispatch
		before = len(b.diagErrors)
		navBefore := b.pendingNav
		var run func(i int)
		run = func(i int) {
			// Steps after the first run from a settle's close, a loop callback
			// outside the job's own recover.
			defer func() {
				if r := recover(); r != nil {
					done()
				}
			}()
			a := &acts[i]
			b.dialogPolicy = a.Dialogs
			b.runAction(a)
			record(StepResult{Matched: a.Matched, Err: a.Err})
			if !a.Matched || a.Err != "" {
				done()
				return
			}
			last := i == len(acts)-1
			budget, wc, stats := step, (*WaitCondition)(nil), (*settleStats)(nil)
			if last {
				budget, wc, stats = final, cond, &st
			}
			settlePoll(vm, c.loop, b, budget, wc, stats, func() {
				if b.pendingNav != navBefore {
					markNavigated()
					done()
					return
				}
				if last {
					done()
					return
				}
				run(i + 1)
			})
		}
		run(0)
	})
	mu.Lock()
	res := BatchResult{Steps: append([]StepResult(nil), steps...), WaitMet: st.met}
	mu.Unlock()
	_ = c.run(ctx, false, nil, nil, func(*goja.Runtime) {
		if n := len(c.bridge.diagErrors); n > before {
			res.Errors = append(res.Errors, c.bridge.diagErrors[before:n]...)
		}
		res.Dialogs, res.DialogsDropped = c.bridge.endDialogs()
	})
	return res, err
}
