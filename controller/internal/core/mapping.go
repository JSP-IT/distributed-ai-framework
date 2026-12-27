package core

import (
	"fmt"
	"strings"
)

// scope is what the input of a task can refer to.
type scope struct {
	item   any
	itemID string
	// stages has the results of the stages this one depends on. A failed dependency is nil.
	stages map[string]any
	// each has one scope for each item, for a stage that runs once for the whole job.
	each []scope
}

// resolve fills the references in the input of a stage:
//
//	"$item"              the item's input            "$item.name"           a field of it
//	"$itemId"            the item's id               "$stages.extract.text" a field of an earlier result
//	{"$each": template}  a list with the template filled for each item (in a stage with scope "job")
//	"$$text"             the text "$text"
//
// Only whole strings are references; nothing is ever put inside another text, so a document cannot add references.
func resolve(template any, s *scope) (any, error) {
	switch t := template.(type) {
	case string:
		if !strings.HasPrefix(t, "$") {
			return t, nil
		}
		if strings.HasPrefix(t, "$$") {
			return t[1:], nil
		}
		return reference(t, s)
	case []any:
		out := make([]any, len(t))
		for i, v := range t {
			r, err := resolve(v, s)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case map[string]any:
		if inner, ok := t["$each"]; ok {
			if len(t) != 1 || s.each == nil {
				return nil, fmt.Errorf(`"$each" stands alone in its object, in a stage with scope "job"`)
			}
			out := make([]any, len(s.each))
			for i := range s.each {
				r, err := resolve(inner, &s.each[i])
				if err != nil {
					return nil, err
				}
				out[i] = r
			}
			return out, nil
		}
		out := make(map[string]any, len(t))
		for k, v := range t {
			r, err := resolve(v, s)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	}
	return template, nil
}

func reference(ref string, s *scope) (any, error) {
	parts := strings.Split(ref, ".")
	switch parts[0] {
	case "$itemId":
		if s.each == nil && len(parts) == 1 {
			return s.itemID, nil
		}
	case "$item":
		if s.each == nil {
			return walk(ref, s.item, parts[1:])
		}
	case "$stages":
		if len(parts) < 2 {
			break
		}
		v, ok := s.stages[parts[1]]
		if !ok {
			return nil, fmt.Errorf("%s: the stage is not among the dependencies", ref)
		}
		return walk(ref, v, parts[2:])
	}
	return nil, fmt.Errorf("%s cannot be used here", ref)
}

func walk(ref string, v any, path []string) (any, error) {
	for _, p := range path {
		if v == nil {
			return nil, nil // the dependency failed, and the stage has allowed it
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: %q is not in an object", ref, p)
		}
		if v, ok = m[p]; !ok {
			return nil, fmt.Errorf("%s: there is no %q", ref, p)
		}
	}
	return v, nil
}
