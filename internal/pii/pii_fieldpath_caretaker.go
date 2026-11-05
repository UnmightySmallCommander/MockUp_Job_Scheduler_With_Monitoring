package pii

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// Applying already-decided transformations to a JSON payload.
//
// This file does NOT decide anything. It does not look at findings, rules or actions, and it does not build a
// replacement string. It is handed a list of Transformations that the caller already resolved (see
// pii_transformation.go for why that matters) and its only job is to put each one into the right string.
//
// RFC-006 §25 Structured JSON Processing: a JSON payload is scanned leaf by leaf, so a finding's offsets are
// relative to ITS OWN leaf value, not to the payload text. That is why the transformations are grouped by
// Transformation.FieldPath here and applied one leaf at a time, instead of being spliced into the payload
// string: payload-wide splicing with leaf-relative offsets is what used to corrupt the document.
//
// It fails CLOSED (RFC-006 §2, §12): any payload that is not valid JSON, any path that does not resolve to a
// string, any offsets outside that string, and any text that is not what was detected are all errors. The caller
// must then withhold the payload rather than store it, because "we could not rewrite it" means the raw value
// would otherwise survive.

// ApplyTransformationsToJSON rewrites a JSON payload with transformations the caller has already resolved,
// grouping them by the field path each one names. It returns the rewritten payload, or an error.
//
// Guarantees worth keeping in mind:
//   - the payload may have ANY JSON shape at the top level (object, array, string or number). An earlier version
//     only handled an object, so a payload such as [{"email":"a@b.com"}] was detected, vaulted, and then stored
//     with the raw value still in it.
//   - numbers are preserved exactly as written (json.Number), so 12345678901234567890 does not come back as
//     1.2345678901234567e+19.
//   - an empty list returns the payload byte-for-byte, with its original spacing and key order.
func ApplyTransformationsToJSON(payload string, transformations []Transformation) (string, error) {
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()

	var root interface{}
	if err := dec.Decode(&root); err != nil {
		return "", err
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", errors.New("pii: payload has data after the JSON value")
	}

	// Nothing to do: hand the payload back untouched rather than re-marshalling it, which would reorder object
	// keys and drop the caller's spacing for no reason.
	if len(transformations) == 0 {
		return payload, nil
	}

	byPath := make(map[string][]Transformation)
	for _, t := range transformations {
		byPath[t.FieldPath] = append(byPath[t.FieldPath], t)
	}

	// Sorted so that a payload with several bad paths always reports the same one first.
	paths := make([]string, 0, len(byPath))
	for path := range byPath {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	for _, path := range paths {
		list := byPath[path]

		leaf, ok := getStringAtPath(root, path)
		if !ok {
			// An empty path on a payload that is not itself one JSON string almost always means the caller built
			// its transformations without setting FieldPath. That compiles (the field is just zero), applies
			// cleanly to plain text, and fails on EVERY JSON payload -- so say so here rather than making the
			// next person work it out from a withheld payload.
			if path == "" {
				return "", fmt.Errorf("pii: no string at the root of the payload -- a transformation was built without a FieldPath, " +
					"so it cannot be matched to a value in a JSON payload (see Transformation.FieldPath)")
			}
			return "", fmt.Errorf("pii: no string at field path %q", path)
		}

		// The offsets were produced from the NFC form of this value (see NormalizeForScan), so they are applied
		// to the NFC form too.
		text := NormalizeForScan(leaf)

		for _, t := range list {
			if t.Start < 0 || t.Start >= t.End || t.End > len(text) {
				return "", fmt.Errorf("pii: offsets %d..%d are outside the value at field path %q", t.Start, t.End, path)
			}
			if t.Expect != "" && text[t.Start:t.End] != t.Expect {
				return "", fmt.Errorf("pii: the text at %d..%d of field path %q is not what was detected", t.Start, t.End, path)
			}
		}

		newRoot, ok := setStringAtPath(root, path, ApplyTransformations(text, list))
		if !ok {
			return "", fmt.Errorf("pii: could not write field path %q", path)
		}
		root = newRoot
	}

	out, err := json.Marshal(root)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// pathStep is one hop of a field path: either into an object by key, or into an array by index.
type pathStep struct {
	key     string
	index   int
	isIndex bool
}

// parseFieldPath splits a field path into the hops needed to walk to it.
//
// It has to understand exactly the grammar walkJSON and jsonChildPath produce, or it will resolve to the wrong
// node: an object member is joined with ".", an array element is suffixed with "[n]", and a key that itself
// contains ".", "[", "]" or "\" is escaped with a backslash. Splitting on "." with strings.Split -- which this
// function used to do -- therefore broke any key containing a dot, sending the rewrite to a node that did not
// exist (or, worse, to a different one).
//
// An empty path means the root value itself. Note that a payload of {"":"..."} also produces the empty path, so
// the two cannot be told apart; resolving the root wins, and the other case fails the string check below and is
// withheld rather than mis-written.
func parseFieldPath(path string) ([]pathStep, bool) {
	if path == "" {
		return nil, true
	}

	var steps []pathStep
	var key strings.Builder

	// True while a key segment is open. It starts true, becomes true again after every ".", and goes false once
	// the segment's key has been emitted, so that "a[0].b" does not read an empty key between "[0]" and "b".
	keyOpen := true

	// Whether the segment being read was opened by a ".". It decides what an EMPTY key before a "[" means: at the
	// very start of the path there is no key at all and the array is this level ("[0]" is a root array), but after
	// a "." the empty key is a real one -- [{"":["x"]}] gives "[0].[0]", where the middle segment is the "" key.
	afterDot := false

	flushKey := func() {
		steps = append(steps, pathStep{key: key.String()})
		key.Reset()
		keyOpen = false
	}

	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '\\':
			if i+1 >= len(path) {
				return nil, false // a trailing backslash escapes nothing
			}
			key.WriteByte(path[i+1])
			i++

		case '.':
			if keyOpen {
				flushKey() // an empty segment here is a real empty key, e.g. {"a":{"":...}} -> "a."
			}
			keyOpen = true
			afterDot = true

		case '[':
			end := strings.IndexByte(path[i:], ']')
			if end < 0 {
				return nil, false
			}
			n, err := strconv.Atoi(path[i+1 : i+end])
			if err != nil {
				return nil, false
			}
			if keyOpen {
				// No key before the bracket, at the start of the path, means the array IS this level ("[0]").
				// After a ".", an empty key is a real key and must still be stepped into.
				if key.Len() > 0 || afterDot {
					flushKey()
				}
				keyOpen = false
				key.Reset()
			}
			steps = append(steps, pathStep{index: n, isIndex: true})
			i += end

		default:
			key.WriteByte(path[i])
		}
	}

	if keyOpen {
		flushKey()
	}
	return steps, true
}

// resolvePath walks root to the node a field path names. It returns false rather than panicking on any path that
// does not fit the document: a malformed path must cost one withheld payload, not the whole request.
func resolvePath(root interface{}, path string) (interface{}, bool) {
	steps, ok := parseFieldPath(path)
	if !ok {
		return nil, false
	}

	// The empty path means the root value itself -- but {"":"..."} produces the empty path too, because
	// jsonChildPath("", "") is "". The two cannot be told apart from the path text, so try the root first and
	// fall back to a "" member when the root is not itself a string.
	if len(steps) == 0 {
		if _, isString := root.(string); isString {
			return root, true
		}
		if obj, isObject := root.(map[string]interface{}); isObject {
			if value, exists := obj[""]; exists {
				return value, true
			}
		}
		return root, true // not a string: the caller's own check reports it
	}

	current := root
	for _, step := range steps {
		if step.isIndex {
			arr, ok := current.([]interface{})
			if !ok || step.index < 0 || step.index >= len(arr) {
				return nil, false
			}
			current = arr[step.index]
			continue
		}

		obj, ok := current.(map[string]interface{})
		if !ok {
			return nil, false
		}
		value, exists := obj[step.key]
		if !exists {
			return nil, false
		}
		current = value
	}
	return current, true
}

// getStringAtPath is the string value at a field path, and whether there was one. A path that resolves to an
// object, an array or a number is not a string, so it reports false.
func getStringAtPath(root interface{}, path string) (string, bool) {
	node, ok := resolvePath(root, path)
	if !ok {
		return "", false
	}
	s, ok := node.(string)
	return s, ok
}

// setStringAtPath writes value at a field path, in place, and reports whether it could. Only a path that already
// holds a string is written: this is only ever used to replace text that was just read from the same place, so
// anything else means the path resolved somewhere unintended and the caller should withhold the payload.
//
// It returns the root to keep, because a payload that is itself a single JSON string has nothing to write into --
// the new root IS the new value. For every other shape the returned root is the one passed in, mutated in place.
func setStringAtPath(root interface{}, path string, value string) (interface{}, bool) {
	steps, ok := parseFieldPath(path)
	if !ok {
		return root, false
	}

	// Mirrors the empty-path handling in resolvePath: the root itself, or else the "" member of a root object.
	if len(steps) == 0 {
		if _, isString := root.(string); isString {
			return value, true // a payload that is one JSON string has nothing to write into: it IS the new root
		}
		if obj, isObject := root.(map[string]interface{}); isObject {
			if existing, exists := obj[""]; exists {
				if _, isString := existing.(string); !isString {
					return root, false
				}
				obj[""] = value
				return root, true
			}
		}
		return root, false
	}

	parent := root
	for _, step := range steps[:len(steps)-1] {
		if step.isIndex {
			arr, ok := parent.([]interface{})
			if !ok || step.index < 0 || step.index >= len(arr) {
				return root, false
			}
			parent = arr[step.index]
			continue
		}

		obj, ok := parent.(map[string]interface{})
		if !ok {
			return root, false
		}
		next, exists := obj[step.key]
		if !exists {
			return root, false
		}
		parent = next
	}

	last := steps[len(steps)-1]

	if last.isIndex {
		arr, ok := parent.([]interface{})
		if !ok || last.index < 0 || last.index >= len(arr) {
			return root, false
		}
		if _, isString := arr[last.index].(string); !isString {
			return root, false
		}
		arr[last.index] = value
		return root, true
	}

	obj, ok := parent.(map[string]interface{})
	if !ok {
		return root, false
	}
	if _, isString := obj[last.key].(string); !isString {
		return root, false
	}
	obj[last.key] = value
	return root, true
}
