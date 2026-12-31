package l2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

// Table names a contract table.
type Table struct {
	Contract string
	Name     string
}

// Query is a node-side filter, such as {"symbol": "BEE"}.
type Query map[string]any

// Index orders Find results.
type Index struct {
	Index      string `json:"index"`
	Descending bool   `json:"descending"`
}

// FindOptions pages a Find. The zero value asks for the first MaxLimit rows.
type FindOptions struct {
	Limit   int
	Offset  int
	Indexes []Index
}

const (
	// MaxLimit is the most rows one Find can return.
	MaxLimit = 1000
	// MaxOffset is the largest offset a node accepts.
	MaxOffset = 100000
)

// ErrNoTable is returned when the node has no such contract table.
var ErrNoTable = errors.New("l2: no such table")

type findParams struct {
	Contract string  `json:"contract"`
	Table    string  `json:"table"`
	Query    Query   `json:"query"`
	Limit    int     `json:"limit,omitempty"`
	Offset   int     `json:"offset,omitempty"`
	Indexes  []Index `json:"indexes,omitempty"`
}

// Tables hold current values only; there is no way to read them as of a past block.

// FindOne decodes the first matching row into out and reports whether there was one.
func (c *Client) FindOne(ctx context.Context, t Table, q Query, out any) (bool, error) {
	if q == nil {
		q = Query{}
	}
	var raw json.RawMessage
	if err := c.call(ctx, "contracts", "findOne", findParams{Contract: t.Contract, Table: t.Name, Query: q}, &raw); err != nil {
		return false, err
	}
	if string(raw) == "null" {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

// Find returns one page of matching rows.
func (c *Client) Find(ctx context.Context, t Table, q Query, opts FindOptions) ([]json.RawMessage, error) {
	if q == nil {
		q = Query{}
	}
	if opts.Limit == 0 {
		opts.Limit = MaxLimit
	}
	if opts.Limit < 0 || opts.Limit > MaxLimit || opts.Offset < 0 || opts.Offset > MaxOffset {
		return nil, fmt.Errorf("l2: limit must be 1 to %d and offset 0 to %d", MaxLimit, MaxOffset)
	}
	var rows []json.RawMessage
	params := findParams{t.Contract, t.Name, q, opts.Limit, opts.Offset, opts.Indexes}
	if err := c.call(ctx, "contracts", "find", params, &rows); err != nil {
		return nil, err
	}
	// The node answers null for a missing table and [] for no matches.
	if rows == nil {
		return nil, fmt.Errorf("%w: %s.%s", ErrNoTable, t.Contract, t.Name)
	}
	return rows, nil
}

// FindAll returns every matching row, paging by _id so it is not bound by MaxOffset.
// The query must not filter on _id. The pages are not one snapshot: rows can change
// between them.
func (c *Client) FindAll(ctx context.Context, t Table, q Query) ([]json.RawMessage, error) {
	if _, ok := q["_id"]; ok {
		return nil, errors.New("l2: FindAll pages by _id; the query cannot filter on it")
	}
	page := maps.Clone(q)
	if page == nil {
		page = Query{}
	}
	opts := FindOptions{Indexes: []Index{{Index: "_id"}}}
	var all []json.RawMessage
	var last uint64
	for {
		rows, err := c.Find(ctx, t, page, opts)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) < MaxLimit {
			return all, nil
		}
		var row struct {
			ID uint64 `json:"_id"`
		}
		if err := json.Unmarshal(rows[len(rows)-1], &row); err != nil {
			return nil, fmt.Errorf("l2: row _id in %s.%s: %w", t.Contract, t.Name, err)
		}
		if row.ID <= last {
			return nil, fmt.Errorf("l2: _id did not advance in %s.%s", t.Contract, t.Name)
		}
		last = row.ID
		page["_id"] = map[string]any{"$gt": last}
	}
}
