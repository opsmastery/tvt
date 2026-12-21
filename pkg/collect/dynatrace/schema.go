package dynatrace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"unicode/utf8"
)

// settingsSchemasPath serves one settings schema by ID.
const settingsSchemasPath = "/platform/classic/environment-api/v2/settings/schemas/"

// Schema is a Dynatrace settings schema: what an object of it may hold.
// tvt reads it to check a snippet it prints, never to write an object.
type Schema struct {
	ID         string                `json:"schemaId"`
	Version    string                `json:"version"`
	Properties map[string]schemaProp `json:"properties"`
	Types      map[string]struct {
		Properties map[string]schemaProp `json:"properties"`
	} `json:"types"`
	Enums map[string]struct {
		Items []struct {
			Value any `json:"value"`
		} `json:"items"`
	} `json:"enums"`
}

type schemaProp struct {
	// Type is a name ("text", "boolean", "list") or {"$ref": "#/types/X"}.
	Type         json.RawMessage     `json:"type"`
	Items        *schemaProp         `json:"items"`
	Nullable     bool                `json:"nullable"`
	Default      json.RawMessage     `json:"default"`
	Precondition *schemaPrecondition `json:"precondition"`
	Constraints  []struct {
		Type      string `json:"type"`
		MinLength *int   `json:"minLength"`
		MaxLength *int   `json:"maxLength"`
		Pattern   string `json:"pattern"`
	} `json:"constraints"`
}

type schemaPrecondition struct {
	Type          string                `json:"type"`
	Property      string                `json:"property"`
	ExpectedValue any                   `json:"expectedValue"`
	Precondition  *schemaPrecondition   `json:"precondition"`
	Preconditions []*schemaPrecondition `json:"preconditions"`
}

// SettingsSchema reads one settings schema.
func (c *Client) SettingsSchema(ctx context.Context, id string) (*Schema, error) {
	var s Schema
	if err := c.Get(ctx, Platform, settingsSchemasPath+url.PathEscape(id), nil, &s); err != nil {
		return nil, fmt.Errorf("settings schema %s: %w", id, err)
	}
	if s.ID != id || len(s.Properties) == 0 {
		return nil, fmt.Errorf("dynatrace: settings schema %s: the answer is not that schema", id)
	}
	return &s, nil
}

// Check says whether value could be stored as an object of the schema
// (typeName empty) or as one of its named types: every property is one
// the schema has, of its type, within its enum and its length and
// pattern limits, and every property the schema requires is there.
//
// It checks structure, not meaning. Dynatrace runs more checks when an
// object is written (a matcher's own syntax, uniqueness across objects),
// and tvt writes none. A precondition of a kind this does not know is
// taken as holding, so the property it guards is allowed and not required.
func (s *Schema) Check(typeName string, value any) error {
	props := s.Properties
	if typeName != "" {
		t, ok := s.Types[typeName]
		if !ok {
			return fmt.Errorf("schema %s has no type %s", s.ID, typeName)
		}
		props = t.Properties
	}
	return s.checkObject(s.ID+" "+typeName, props, value)
}

func (s *Schema) checkObject(path string, props map[string]schemaProp, value any) error {
	obj, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s: not an object", path)
	}
	names := make([]string, 0, len(obj))
	for k := range obj {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		p, ok := props[k]
		if !ok {
			return fmt.Errorf("%s: the schema has no property %q", path, k)
		}
		if holds, known := p.Precondition.holds(obj); known && !holds {
			return fmt.Errorf("%s: %q does not apply to this object", path, k)
		}
		if obj[k] == nil {
			if !p.Nullable {
				return fmt.Errorf("%s: %q must not be null", path, k)
			}
			continue
		}
		if err := s.checkValue(path+"."+k, p, obj[k]); err != nil {
			return err
		}
	}
	required := make([]string, 0, len(props))
	for k, p := range props {
		if _, has := obj[k]; has || p.Nullable || len(p.Default) > 0 {
			continue
		}
		if holds, known := p.Precondition.holds(obj); !known || !holds {
			continue
		}
		required = append(required, k)
	}
	if len(required) > 0 {
		sort.Strings(required)
		return fmt.Errorf("%s: %q is required", path, required[0])
	}
	return nil
}

// holds evaluates a precondition against the object it guards a property
// of. known is false for a kind of precondition this does not read. No
// precondition holds, and is known.
func (p *schemaPrecondition) holds(obj map[string]any) (holds, known bool) {
	if p == nil {
		return true, true
	}
	switch p.Type {
	case "EQUALS":
		return obj[p.Property] == p.ExpectedValue, true
	case "NOT":
		if p.Precondition == nil {
			return true, false
		}
		h, k := p.Precondition.holds(obj)
		return !h, k
	case "AND", "OR":
		all, some := true, false
		for _, c := range p.Preconditions {
			h, k := c.holds(obj)
			if !k {
				return true, false
			}
			all, some = all && h, some || h
		}
		if p.Type == "AND" {
			return all, true
		}
		return some, true
	}
	return true, false
}

func (s *Schema) checkValue(path string, p schemaProp, v any) error {
	var name string
	var ref struct {
		Ref string `json:"$ref"`
	}
	if json.Unmarshal(p.Type, &name) != nil {
		if err := json.Unmarshal(p.Type, &ref); err != nil || ref.Ref == "" {
			return fmt.Errorf("%s: the schema's type could not be read", path)
		}
	}
	if ref.Ref != "" {
		const types, enums = "#/types/", "#/enums/"
		switch {
		case len(ref.Ref) > len(types) && ref.Ref[:len(types)] == types:
			t, ok := s.Types[ref.Ref[len(types):]]
			if !ok {
				return fmt.Errorf("%s: the schema has no type %s", path, ref.Ref)
			}
			return s.checkObject(path, t.Properties, v)
		case len(ref.Ref) > len(enums) && ref.Ref[:len(enums)] == enums:
			e, ok := s.Enums[ref.Ref[len(enums):]]
			if !ok {
				return fmt.Errorf("%s: the schema has no enum %s", path, ref.Ref)
			}
			for _, it := range e.Items {
				if it.Value == v {
					return nil
				}
			}
			return fmt.Errorf("%s: %v is not a value of %s", path, v, ref.Ref[len(enums):])
		}
		return fmt.Errorf("%s: the schema's type %s could not be read", path, ref.Ref)
	}
	switch name {
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s: not a boolean", path)
		}
	case "integer", "float":
		f, ok := v.(float64)
		if !ok || (name == "integer" && f != float64(int64(f))) {
			return fmt.Errorf("%s: not a %s", path, name)
		}
	case "list", "set":
		items, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: not a list", path)
		}
		if p.Items == nil {
			return fmt.Errorf("%s: the schema does not say what the list holds", path)
		}
		for i, it := range items {
			if err := s.checkValue(fmt.Sprintf("%s[%d]", path, i), *p.Items, it); err != nil {
				return err
			}
		}
	default:
		// text and its kin (secret, local_time, a setting's own ID types)
		// are strings on the wire.
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s: not text", path)
		}
		for _, c := range p.Constraints {
			n := utf8.RuneCountInString(str)
			switch c.Type {
			case "NOT_BLANK":
				if regexp.MustCompile(`^\s*$`).MatchString(str) {
					return fmt.Errorf("%s: must not be blank", path)
				}
			case "LENGTH":
				if (c.MinLength != nil && n < *c.MinLength) || (c.MaxLength != nil && n > *c.MaxLength) {
					return fmt.Errorf("%s: %d characters is outside the schema's length limits", path, n)
				}
			case "PATTERN":
				// Java's regular expressions are wider than Go's: a
				// pattern Go cannot compile is not checked.
				if re, err := regexp.Compile(c.Pattern); err == nil && c.Pattern != "" && !re.MatchString(str) {
					return fmt.Errorf("%s: does not match the schema's pattern %s", path, c.Pattern)
				}
			}
		}
	}
	return nil
}
