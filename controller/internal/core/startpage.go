package core

import (
	"context"
	"time"
)

// StartPage is what a common start page of several applications shows of this one: numbers and days only.
type StartPage struct {
	Version int             `json:"version"`
	Items   []StartPageItem `json:"items"`
	// Keys is missing for those who cannot renew them, and empty when nothing ends.
	Keys []StartPageKey `json:"keys,omitzero"`
}

// StartPageItem is one number. Path is the page of the console that shows the same things to the same person.
type StartPageItem struct {
	Key       string `json:"key"`
	Value     int    `json:"value"`
	Unit      string `json:"unit"`
	Of        *int   `json:"of,omitempty"`
	Attention bool   `json:"attention"`
	Path      string `json:"path"`
}

// StartPageKey is an access that has an end.
type StartPageKey struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	ExpiresOn string `json:"expiresOn"`
	Path      string `json:"path"`
}

// StartPage counts only what the principal can see in the console.
func (e *Engine) StartPage(ctx context.Context, p *Principal) (*StartPage, error) {
	var nodes, open, failed, waiting int
	var away []string
	err := e.db.QueryRow(ctx, `select (select count(*)::int from nodes where status = 'active'),
		(select coalesce(array_agg(id::text), '{}') from nodes where status = 'active' and coalesce(last_seen_at, enrolled_at) < now() - interval '24 hours'),
		(select count(*)::int from jobs where status in ('queued', 'running') and classification = any($1)),
		(select count(*)::int from jobs where status in ('partial', 'failed') and finished_at > now() - interval '24 hours' and classification = any($1)),
		(select count(*)::int from enrollments where status = 'pending')`, p.levels()).Scan(&nodes, &away, &open, &failed, &waiting)
	if err != nil {
		return nil, err
	}
	accepting, missing := 0, false
	e.mu.Lock()
	for _, n := range e.nodes {
		if n.session != nil && n.view().Accepting {
			accepting++
		}
	}
	for _, id := range away {
		if n := e.nodes[id]; n == nil || n.session == nil {
			missing = true
		}
	}
	e.mu.Unlock()
	s := &StartPage{Version: 1, Items: []StartPageItem{
		{Key: "nodes.online", Value: accepting, Unit: "count", Of: &nodes, Attention: accepting == 0 || missing, Path: "/nodes"},
		{Key: "jobs.open", Value: open, Unit: "count", Path: "/jobs?status=queued,running"},
		{Key: "jobs.failed", Value: failed, Unit: "count", Attention: failed > 0, Path: "/jobs?status=partial,failed"},
	}}
	if !p.Can("admin") {
		return s, nil
	}
	s.Items = append(s.Items, StartPageItem{Key: "enrollments.waiting", Value: waiting, Unit: "count", Attention: waiting > 0, Path: "/enrollment"})
	type row struct {
		Name string
		Ends time.Time
	}
	keys, err := query[row](ctx, e, `select name, expires_at from api_tokens where revoked_at is null and expires_at > now() order by expires_at, name`)
	if err != nil {
		return nil, err
	}
	s.Keys = []StartPageKey{}
	for _, k := range keys {
		s.Keys = append(s.Keys, StartPageKey{Key: "apiToken", Name: k.Name, ExpiresOn: k.Ends.UTC().Format(time.DateOnly), Path: "/access"})
	}
	return s, nil
}
