package llm

import (
	"context"
	"testing"
	"time"
)

func TestSimulateModes(t *testing.T) {
	SimulatedTimeout = 20 * time.Millisecond
	ctx := context.Background()
	withTools := Request{Tools: []ToolSpec{{Name: "get_progress"}}}
	cases := []struct {
		mode FailureMode
		kind Kind
	}{
		{FailUnavailable, KindUnavailable},
		{FailTimeout, KindTimeout},
		{FailRateLimited, KindRateLimited},
		{FailAuth, KindAuth},
	}
	for _, c := range cases {
		_, err := Simulate(c.mode).Generate(ctx, withTools)
		if KindOf(err) != c.kind {
			t.Errorf("%s: kind %q, want %q (err %v)", c.mode, KindOf(err), c.kind, err)
		}
	}

	if resp, err := Simulate(FailInvalidOutput).Generate(ctx, withTools); err != nil || resp.Content != "" || len(resp.ToolCalls) != 0 {
		t.Errorf("invalid_output must be a 200 with an empty body: %+v %v", resp, err)
	}

	mid := Simulate(FailMidLoop)
	resp, err := mid.Generate(ctx, withTools)
	if err != nil || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "get_progress" {
		t.Fatalf("mid_loop first call should request a read-only tool: %+v %v", resp, err)
	}
	if _, err := mid.Generate(ctx, withTools); KindOf(err) != KindUnavailable {
		t.Errorf("mid_loop second call: %v", err)
	}
	if _, err := Simulate(FailMidLoop).Generate(ctx, Request{}); KindOf(err) != KindUnavailable {
		t.Errorf("mid_loop without tools (evaluator) must fail at once: %v", err)
	}

	if Simulate(FailNone) != nil || Simulate("bogus") != nil {
		t.Error("none and unknown modes must not simulate")
	}
}

func TestSimulatedTimeoutHonoursContext(t *testing.T) {
	SimulatedTimeout = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Simulate(FailTimeout).Generate(ctx, Request{})
	if KindOf(err) != KindTimeout || time.Since(start) > 5*time.Second {
		t.Fatalf("timeout mode must stop at the caller's deadline: %v after %s", err, time.Since(start))
	}
}
