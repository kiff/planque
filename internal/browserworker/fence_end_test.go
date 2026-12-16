package browserworker

import (
	"sync"
	"testing"
	"time"
)

// A step that ends while its send's hold is being decided answers that send
// with the hold it kept, never without it: planque hands a held send to the
// person only by the hold's id and digest. A send noted once the step is over
// isn't the step's and is never judged for a hold.
// Plant: the end not waiting for the decision answers the send unnamed.
func TestAStepEndingWhileItsHoldIsDecidedNamesTheHold(t *testing.T) {
	var f sendFence
	f.init(nil, []string{"shop.example"}, nil, true)
	end := f.step(func() {})
	_, h := f.check("POST", "https://shop.example/cart", true, nil, true)
	if h == nil {
		t.Fatal("the step's send wasn't taken for a hold")
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		f.decided(h, "hs_1", "d1", "")
	}()
	got := end()
	if got == nil || got.Hold != "hs_1" || got.Digest != "d1" {
		t.Fatalf("the step answered %+v, want its send with hold hs_1 and digest d1", got)
	}
	if _, late := f.check("POST", "https://shop.example/cart", true, nil, true); late != nil {
		t.Fatalf("a send after the step's end was taken for a hold: %+v", late)
	}
}

// However the step's end and its send's note interleave, the step never
// answers a send whose hold is then kept without its id.
func TestAStepNeverAnswersASendItKeepsUnnamed(t *testing.T) {
	for i := 0; i < 5000; i++ {
		var f sendFence
		f.init(nil, []string{"shop.example"}, nil, true)
		end := f.step(func() {})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, h := f.check("POST", "https://shop.example/cart", true, nil, true); h != nil {
				f.decided(h, "hs_1", "d1", "")
			}
		}()
		h := end()
		wg.Wait()
		if h != nil && h.Hold == "" {
			t.Fatalf("try %d: the step answered a send it kept, without its hold", i)
		}
	}
}

// The interleaving the lock order closes, forced: a holdable send's note
// starts while the step is still acting, the step's end takes the fence's
// lock and stores that the step is over, and only then does the note get
// the lock. The note must see the step over and judge nothing for a hold.
// Plant: note reading acting before it takes the lock (the old order)
// takes the send for a hold after the step already answered.
func TestASendNotedAsTheStepEndsIsNeverTakenForAHold(t *testing.T) {
	var f sendFence
	f.init(nil, []string{"shop.example"}, nil, true)
	_ = f.step(func() {})
	f.mu.Lock()
	got := make(chan bool, 1)
	go func() {
		_, h := f.check("POST", "https://shop.example/cart", true, nil, true)
		got <- h != nil
	}()
	// The note is under way and waits for the lock the step's end holds.
	time.Sleep(50 * time.Millisecond)
	f.acting.Store(false)
	f.mu.Unlock()
	if <-got {
		t.Fatal("a send noted as the step ended was taken for a hold the step's answer can't name")
	}
}
