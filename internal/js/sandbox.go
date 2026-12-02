package js

import (
	"errors"
	"fmt"
	"time"

	"github.com/dop251/goja"
)

func init() {
	execWithBudgetHook = execWithBudget
}

// execWithBudget runs fn under the per-script timeout, the remaining page
// budget, context cancellation and Go panic recovery.
func execWithBudget(r *pageRuntime, label string, fn func() (goja.Value, error)) (v goja.Value, err error) {
	if cerr := r.ctx.Err(); cerr != nil {
		r.budgetExhausted = true
		return nil, cerr
	}
	if r.budgetExhausted || r.remainingBudget() <= 0 {
		r.budgetExhausted = true
		return nil, ErrPageBudget
	}

	timeout := r.scriptTimeout
	if rem := r.remainingBudget(); rem < timeout {
		timeout = rem
	}
	if timeout <= 0 {
		r.budgetExhausted = true
		return nil, ErrPageBudget
	}

	r.vm.ClearInterrupt()

	cancelled := false
	timer := time.AfterFunc(timeout, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !cancelled {
			r.vm.Interrupt("js timeout")
		}
	})

	var done chan struct{}
	if ctxDone := r.ctx.Done(); ctxDone != nil {
		done = make(chan struct{})
		go func() {
			select {
			case <-ctxDone:
				r.mu.Lock()
				defer r.mu.Unlock()
				if !cancelled {
					r.vm.Interrupt("js context cancelled")
				}
			case <-done:
			}
		}()
	}

	defer func() {
		r.mu.Lock()
		cancelled = true
		timer.Stop()
		r.mu.Unlock()
		if done != nil {
			close(done)
		}

		if rec := recover(); rec != nil {
			v = nil
			err = fmt.Errorf("%s: recovered panic: %v", label, rec)
			return
		}
		if err != nil {
			var ie *goja.InterruptedError
			if errors.As(err, &ie) {
				if cerr := r.ctx.Err(); cerr != nil {
					r.budgetExhausted = true
					err = fmt.Errorf("%s: %w", label, cerr)
				} else if r.remainingBudget() <= 0 {
					r.budgetExhausted = true
					err = fmt.Errorf("%s: %w", label, ErrPageBudget)
				} else {
					err = fmt.Errorf("%s: %w", label, ErrScriptTimeout)
				}
			}
		}
		// Make sure a late interrupt can never leak into the next turn.
		r.vm.ClearInterrupt()
	}()

	return fn()
}

// execScript compiles and runs code as a classic script under the sandbox guard.
func execScript(r *pageRuntime, name, code string) error {
	prog, err := goja.Compile(name, code, false)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	_, err = r.execGuarded(name, func() (goja.Value, error) {
		return r.vm.RunProgram(prog)
	})
	return err
}
