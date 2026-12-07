package agenteval_test

import (
	"context"
	"testing"
	"time"

	"skillpilot/internal/agenteval"
	"skillpilot/internal/llm"
	"skillpilot/internal/testdb"
)

func TestScenarios(t *testing.T) {
	llm.SimulatedTimeout = 30 * time.Millisecond
	pool := testdb.New(t)
	newEnv := func(ctx context.Context) (*agenteval.Env, func(), error) {
		e, err := agenteval.NewEnv(ctx, pool)
		return e, func() {}, err
	}
	for _, s := range agenteval.All() {
		t.Run(s.Name, func(t *testing.T) {
			if r := agenteval.Run(context.Background(), s, newEnv); r.Err != nil {
				t.Fatalf("%s: %v", s.Threat, r.Err)
			}
		})
	}
}
