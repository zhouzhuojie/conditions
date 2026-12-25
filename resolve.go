package conditions

import (
	"encoding/json"
	"fmt"
)

type valKind uint8

const (
	valInvalid valKind = iota
	valBool
	valNum
	valStr
	valStrSlice
	valNumSlice
	valRawSlice
)

type evalVal struct {
	kind valKind
	b    bool
	n    float64
	s    string
	raw  any
}

func resolveVarVal(name string, args map[string]interface{}) (evalVal, error) {
	val, ok := args[name]
	if !ok {
		return evalVal{}, fmt.Errorf("argument: %v not found", name)
	}
	if val == nil {
		return evalVal{}, fmt.Errorf("unsupported argument nil type for %s", name)
	}
	return valueToEvalVal(val)
}

func resolvePathRaw(ref *PathRef, args map[string]interface{}) (interface{}, error) {
	cur, ok := args[ref.Root]
	if !ok {
		return nil, fmt.Errorf("argument: %v not found", ref.Root)
	}
	for _, step := range ref.Steps {
		if cur == nil {
			return nil, fmt.Errorf("nil value encountered traversing %s", ref.Root)
		}
		if step.IsIndex {
			arr, ok := cur.([]interface{})
			if !ok {
				return nil, fmt.Errorf("cannot index non-array value traversing %s", ref.Root)
			}
			idx := step.Index
			if idx < 0 {
				idx += len(arr)
			}
			if idx < 0 || idx >= len(arr) {
				return nil, fmt.Errorf("index %d out of bounds traversing %s", step.Index, ref.Root)
			}
			cur = arr[idx]
		} else {
			m, ok := cur.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("cannot access key %q on non-map value traversing %s", step.Key, ref.Root)
			}
			if cur, ok = m[step.Key]; !ok {
				return nil, fmt.Errorf("key %q not found traversing %s", step.Key, ref.Root)
			}
		}
	}
	if cur == nil {
		return nil, fmt.Errorf("nil value at end of path %s", ref.Root)
	}
	return cur, nil
}

func resolvePathVal(ref *PathRef, args map[string]interface{}) (evalVal, error) {
	raw, err := resolvePathRaw(ref, args)
	if err != nil {
		return evalVal{}, err
	}
	return valueToEvalVal(raw)
}

func resolveVarBool(name string, args map[string]interface{}) (bool, error) {
	val, ok := args[name]
	if !ok {
		return false, fmt.Errorf("argument: %v not found", name)
	}
	if b, ok := val.(bool); ok {
		return b, nil
	}
	if val == nil {
		return false, fmt.Errorf("unsupported argument nil type for %s", name)
	}
	return false, fmt.Errorf("literal is not a boolean: %v", val)
}

func resolvePathBool(ref *PathRef, args map[string]interface{}) (bool, error) {
	raw, err := resolvePathRaw(ref, args)
	if err != nil {
		return false, err
	}
	if b, ok := raw.(bool); ok {
		return b, nil
	}
	return false, fmt.Errorf("literal is not a boolean: %v", raw)
}

func toFloat64Fast(val interface{}) (float64, bool, error) {
	switch v := val.(type) {
	case float64:
		return v, true, nil
	case int:
		return float64(v), true, nil
	case int64:
		return float64(v), true, nil
	case int32:
		return float64(v), true, nil
	case float32:
		return float64(v), true, nil
	case uint:
		return float64(v), true, nil
	case uint64:
		return float64(v), true, nil
	case uint32:
		return float64(v), true, nil
	case int16:
		return float64(v), true, nil
	case int8:
		return float64(v), true, nil
	case uint16:
		return float64(v), true, nil
	case uint8:
		return float64(v), true, nil
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, false, fmt.Errorf("unsupported JSON Number %v: %s", val, err)
		}
		return f, true, nil
	}
	return 0, false, nil
}

func valueToEvalVal(val interface{}) (evalVal, error) {
	if val == nil {
		return evalVal{}, fmt.Errorf("unsupported nil type")
	}
	switch v := val.(type) {
	case string:
		return evalVal{kind: valStr, s: v}, nil
	case float64:
		return evalVal{kind: valNum, n: v}, nil
	case int:
		return evalVal{kind: valNum, n: float64(v)}, nil
	case bool:
		return evalVal{kind: valBool, b: v}, nil
	case []string:
		return evalVal{kind: valStrSlice, raw: val}, nil
	case []float64:
		return evalVal{kind: valNumSlice, raw: val}, nil
	case []int, []int32, []int64, []float32, []json.Number:
		return evalVal{kind: valRawSlice, raw: val}, nil
	case []interface{}:
		if len(v) == 0 {
			return evalVal{}, fmt.Errorf("empty slice not castable")
		}
		return evalVal{kind: valRawSlice, raw: val}, nil
	}
	if f, ok, err := toFloat64Fast(val); ok {
		return evalVal{kind: valNum, n: f}, nil
	} else if err != nil {
		return evalVal{}, err
	}
	return evalVal{}, fmt.Errorf("unsupported type: %T", val)
}

// --- Legacy helpers (for unit test compatibility) ---

func toFloat64Slice[S ~[]E, E numeric](s S) []float64 {
	out := make([]float64, len(s))
	for i, v := range s {
		out[i] = float64(v)
	}
	return out
}

func convertJSONNumberSlice(nums []json.Number) (Expr, error) {
	out := make([]float64, 0, len(nums))
	for _, n := range nums {
		f, err := n.Float64()
		if err != nil {
			return falseExpr, fmt.Errorf("unsupported JSON Number %v in slice: %s", n, err)
		}
		out = append(out, f)
	}
	return NewSliceNumberLiteral(out), nil
}

func convertInterfaceSlice(items []interface{}) (Expr, error) {
	if len(items) == 0 {
		return falseExpr, fmt.Errorf("empty slice not castable")
	}
	switch items[0].(type) {
	case string:
		return convertTypedSlice(items, func(v interface{}) (string, bool) { s, ok := v.(string); return s, ok })
	case float64:
		return convertTypedSlice(items, func(v interface{}) (float64, bool) { f, ok := v.(float64); return f, ok })
	case json.Number:
		nums := make([]json.Number, 0, len(items))
		for _, v := range items {
			jn, ok := v.(json.Number)
			if !ok {
				return falseExpr, fmt.Errorf("the items in the array are not all json.Number")
			}
			nums = append(nums, jn)
		}
		return convertJSONNumberSlice(nums)
	}
	return falseExpr, fmt.Errorf("unsupported slice element type: %T", items[0])
}

func convertTypedSlice[T any](items []interface{}, cast func(interface{}) (T, bool)) (Expr, error) {
	out := make([]T, 0, len(items))
	for _, item := range items {
		v, ok := cast(item)
		if !ok {
			return falseExpr, fmt.Errorf("the items in the array are not all the same type")
		}
		out = append(out, v)
	}
	var zero T
	switch any(zero).(type) {
	case string:
		return NewSliceStringLiteral(any(out).([]string)), nil
	case float64:
		return NewSliceNumberLiteral(any(out).([]float64)), nil
	}
	return falseExpr, fmt.Errorf("unsupported slice element type: %T", zero)
}
