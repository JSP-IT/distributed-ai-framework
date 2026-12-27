package core

import (
	"encoding/json"
	"testing"
)

func TestResolve(t *testing.T) {
	var item any
	_ = json.Unmarshal([]byte(`{"content": "text $item", "nested": {"n": 1}, "list": [1]}`), &item)
	one := &scope{item: item, itemID: "a", stages: map[string]any{"extract": map[string]any{"text": "$item.content"}, "failed": nil}}
	all := &scope{stages: map[string]any{}, each: []scope{*one, {itemID: "b", stages: map[string]any{"extract": nil, "failed": nil}}}}
	for _, c := range []struct {
		name, template, want string // no want: an error
		s                    *scope
	}{
		{"the whole item", `"$item"`, `{"content":"text $item","list":[1],"nested":{"n":1}}`, one},
		{"fields", `{"a": "$item.nested.n", "b": ["$itemId", 5, null, true]}`, `{"a":1,"b":["a",5,null,true]}`, one},
		{"a reference in a document stays text", `{"x": "$stages.extract.text"}`, `{"x":"$item.content"}`, one},
		{"only whole strings are references", `"see $item.content"`, `"see $item.content"`, one},
		{"escaped", `"$$item"`, `"$item"`, one},
		{"a failed dependency is null", `"$stages.failed.text"`, `null`, one},
		{"each item", `{"items": {"$each": {"id": "$itemId", "t": "$stages.extract.text"}}}`, `{"items":[{"id":"a","t":"$item.content"},{"id":"b","t":null}]}`, all},
		{"a missing field", `"$item.other"`, ``, one},
		{"a field of a list", `"$item.list.0"`, ``, one},
		{"another stage", `"$stages.classify.label"`, ``, one},
		{"stages alone", `"$stages"`, ``, one},
		{"something else", `"$env.HOME"`, ``, one},
		{"each for one item", `{"$each": "$item"}`, ``, one},
		{"each with a neighbour", `{"$each": "$itemId", "x": 1}`, ``, all},
		{"an item in a stage for the whole job", `"$item"`, ``, all},
		{"an id in a stage for the whole job", `"$itemId"`, ``, all},
	} {
		var template any
		if err := json.Unmarshal([]byte(c.template), &template); err != nil {
			t.Fatal(err)
		}
		got, err := resolve(template, c.s)
		raw, _ := json.Marshal(got)
		if (err != nil) != (c.want == "") || (err == nil && string(raw) != c.want) {
			t.Errorf("%s: %s %v, want %s", c.name, raw, err, c.want)
		}
	}
}

func TestPasswords(t *testing.T) {
	h := HashPassword("correct horse battery")
	if !checkPassword(h, "correct horse battery") || checkPassword(h, "correct horse batterY") || checkPassword("", "") || checkPassword("x$y", "") || HashPassword("correct horse battery") == h {
		t.Fatal(h)
	}
}
