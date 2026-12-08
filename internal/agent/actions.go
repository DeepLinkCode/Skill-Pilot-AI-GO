package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"skillpilot/internal/apperr"
	"skillpilot/internal/llm"
)

// ActionTTL is how long a proposed change stays approvable.
const ActionTTL = 24 * time.Hour

// Action statuses.
const (
	ActionPending  = "pending"
	ActionApproved = "approved"
	ActionRejected = "rejected"
	ActionFailed   = "failed"
	ActionExpired  = "expired"
)

// Action is a change the mentor proposed that runs only after the user approves it.
type Action struct {
	ID        int64           `json:"id"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Summary   string          `json:"summary"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// pendingResult is what the model (and the UI's tool log) sees for a call that awaits approval.
func pendingResult(summary string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{
		"status":  "awaiting_user_approval",
		"summary": summary,
		"note":    "Nothing has changed yet. Tell the user to approve or reject it with the buttons under your reply.",
	})
	return b
}

// call runs one model- or fallback-requested tool. Calls that need approval are not executed:
// they are added to reply.Actions and reported as awaiting approval.
func (m *Mentor) call(ctx context.Context, userID int64, name string, args json.RawMessage, reply *Reply) ToolExecution {
	prop, err := m.tools.Propose(ctx, userID, name, args)
	if err != nil {
		exec := ToolExecution{Name: name, Arguments: safeJSON(args), Error: toolErrorMessage(err)}
		reply.Tools = append(reply.Tools, exec)
		return exec
	}
	if prop.Needed {
		llm.Progress(ctx, "Preparing "+name+" for your approval…")
		reply.Actions = append(reply.Actions, Action{Tool: name, Arguments: safeJSON(args), Summary: prop.Summary, Status: ActionPending})
		exec := ToolExecution{Name: name, Arguments: safeJSON(args), OK: true, Pending: true, Result: pendingResult(prop.Summary)}
		reply.Tools = append(reply.Tools, exec)
		return exec
	}
	llm.Progress(ctx, "Running tool "+name+"…")
	exec := m.execute(ctx, userID, name, args)
	reply.Tools = append(reply.Tools, exec)
	return exec
}

func (m *Mentor) saveActions(ctx context.Context, tx pgx.Tx, userID, messageID int64, actions []Action) error {
	for i := range actions {
		a := &actions[i]
		if err := tx.QueryRow(ctx, `INSERT INTO agent_actions (user_id, message_id, tool, arguments, summary)
			VALUES ($1, $2, $3, $4, $5) RETURNING id, created_at`, userID, messageID, a.Tool, []byte(a.Arguments), a.Summary).
			Scan(&a.ID, &a.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

// Decide approves or rejects a pending action owned by userID. Approval runs the tool through
// the same registry (and therefore the same validation and domain rules) as any other call.
// Each action can be decided once; deciding it again returns apperr.ErrConflict.
func (m *Mentor) Decide(ctx context.Context, userID, actionID int64, approve bool) (Action, error) {
	var a Action
	var args []byte
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT id, tool, arguments, summary, status, created_at FROM agent_actions
			WHERE id = $1 AND user_id = $2 FOR UPDATE`, actionID, userID).
			Scan(&a.ID, &a.Tool, &args, &a.Summary, &a.Status, &a.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.ErrNotFound
		}
		if err != nil {
			return err
		}
		if a.Status != ActionPending {
			return fmt.Errorf("%w: this change was already %s", apperr.ErrConflict, a.Status)
		}
		next := ActionRejected
		switch {
		case time.Since(a.CreatedAt) > ActionTTL:
			next = ActionExpired
		case approve:
			next = ActionApproved
		}
		a.Status = next
		_, err = tx.Exec(ctx, `UPDATE agent_actions SET status = $2, decided_at = now() WHERE id = $1`, a.ID, next)
		return err
	})
	if err != nil {
		return Action{}, err
	}
	a.Arguments = args
	if a.Status != ActionApproved {
		if a.Status == ActionExpired {
			return a, fmt.Errorf("%w: this proposal expired; ask the mentor again", apperr.ErrConflict)
		}
		return a, nil
	}
	exec := m.execute(ctx, userID, a.Tool, args)
	if exec.OK {
		a.Result = exec.Result
	} else {
		a.Status, a.Error = ActionFailed, exec.Error
	}
	_, err = m.pool.Exec(ctx, `UPDATE agent_actions SET status = $2, result = $3, error = $4 WHERE id = $1`,
		a.ID, a.Status, nullJSON(a.Result), a.Error)
	return a, err
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return []byte(b)
}

// actionsFor loads the actions attached to the given messages, keyed by message ID.
func (m *Mentor) actionsFor(ctx context.Context, userID int64, messageIDs []int64) (map[int64][]Action, error) {
	out := map[int64][]Action{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	rows, err := m.pool.Query(ctx, `SELECT message_id, id, tool, arguments, summary, status, COALESCE(result, 'null'::jsonb), error, created_at
		FROM agent_actions WHERE user_id = $1 AND message_id = ANY($2) ORDER BY id`, userID, messageIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var mid int64
		var a Action
		var args, res []byte
		if err := rows.Scan(&mid, &a.ID, &a.Tool, &args, &a.Summary, &a.Status, &res, &a.Error, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.Arguments = args
		if string(res) != "null" {
			a.Result = res
		}
		if a.Status == ActionPending && time.Since(a.CreatedAt) > ActionTTL {
			a.Status = ActionExpired
		}
		out[mid] = append(out[mid], a)
	}
	return out, rows.Err()
}
