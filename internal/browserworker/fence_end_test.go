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
