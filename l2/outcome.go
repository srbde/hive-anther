package l2

import (
	"context"
	"fmt"
)

// ActionID is the id the node gives one action. opIndex and opCount describe the
// operation's place in its Hive transaction; actionIndex and actionCount describe the
// action's place in that operation's JSON.
func ActionID(hiveTxID string, opIndex, opCount, actionIndex, actionCount int) string {
	id := hiveTxID
	if opCount > 1 {
		id = fmt.Sprintf("%s-%d", id, opIndex)
	}
	if actionCount > 1 {
		id = fmt.Sprintf("%s-%d", id, actionIndex)
	}
	return id
}

// Outcome is what became of a sent action.
type Outcome int

const (
	// Pending: the node may not have processed the Hive block yet. Ask again.
	Pending Outcome = iota
	// Succeeded: recorded without errors. This does not mean it happened: a contract
	// can skip all or part of an action without an event or an error, as an NFT
	// transfer or burn does. Check the events for the change you expected.
	Succeeded
	// Failed: recorded with errors. Some events may still have happened.
	Failed
	// Missing: the node is past the Hive block and has no record. Badly formed
	// actions are dropped this way.
	Missing
)

func (o Outcome) String() string {
	switch o {
	case Pending:
		return "pending"
	case Succeeded:
		return "succeeded"
	case Failed:
		return "failed"
	case Missing:
		return "missing"
	}
	return fmt.Sprintf("Outcome(%d)", int(o))
}

// Outcome reports on the action with full id actionID, included in Hive block hiveBlock.
// The Logs are set for Succeeded and Failed. Neither says how much of an action was
// done: see the builder's comment and the Logs methods. Some actions, such as nft
// setProperties, emit no events at all.
//
// Missing is only reported once the node has stored a block from a later Hive block, so on
// a quiet chain an absent action stays Pending until other traffic arrives. Missing is
// final only if hiveBlock is irreversible on Hive.
func (c *Client) Outcome(ctx context.Context, actionID string, hiveBlock uint64) (Outcome, Logs, error) {
	// Status is read first so that a block stored between the two calls cannot turn a
	// recorded action into Missing.
	status, err := c.Status(ctx)
	if err != nil {
		return Pending, Logs{}, err
	}
	found, err := c.Transaction(ctx, actionID)
	if err != nil {
		return Pending, Logs{}, err
	}
	switch {
	case len(found) > 1:
		return Pending, Logs{}, fmt.Errorf("l2: %s names a batch of %d actions; pass one action id", actionID, len(found))
	case len(found) == 1:
		logs, err := found[0].Logs()
		if err != nil {
			return Pending, Logs{}, err
		}
		if len(logs.Errors) > 0 {
			return Failed, logs, nil
		}
		return Succeeded, logs, nil
	case status.LastBlockRefHiveBlockNumber > hiveBlock:
		return Missing, Logs{}, nil
	}
	return Pending, Logs{}, nil
}
