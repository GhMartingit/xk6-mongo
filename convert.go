package xk6_mongo

import (
	"fmt"
	"reflect"
	"strconv"

	"github.com/grafana/sobek"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// This file turns the values a k6 script passes in into what the Go driver
// should send to MongoDB. Two things need care (issue #71):
//
//  1. Key order. A JavaScript object has an order, but once k6 exports it
//     to Go it becomes a map, which has none. For sort specs, pipelines and
//     index keys the order is the meaning, so those parameters are taken as
//     the raw sobek.Value and read key by key into a bson.D.
//  2. Extended JSON. {"$oid": "..."}, {"$date": ...}, {"$numberLong": "..."}
//     and the other canonical wrappers are turned into their BSON types
//     instead of being sent as a sub-document with a "$oid" field.

const (
	errFmtIndex   = "index %d: %w"
	errFmtField   = "field %q: %w"
	errFmtExtJSON = "invalid extended JSON %s value: %w"
)

var (
	reflectTypeJSObject = reflect.TypeOf(map[string]any(nil))
	reflectTypeJSArray  = reflect.TypeOf([]any(nil))
)

// extJSONKeys are the single-key Extended JSON wrappers that are read as a
// BSON type. None of them is a MongoDB query, update or aggregation operator.
var extJSONKeys = map[string]struct{}{
	"$oid":               {},
	"$date":              {},
	"$numberInt":         {},
	"$numberLong":        {},
	"$numberDouble":      {},
	"$numberDecimal":     {},
	"$binary":            {},
	"$uuid":              {},
	"$regularExpression": {},
	"$timestamp":         {},
	"$minKey":            {},
	"$maxKey":            {},
	"$symbol":            {},
	"$code":              {},
	"$undefined":         {},
	"$dbPointer":         {},
}

// toBSON converts a value received from a script (or from a Go caller) into
// a value the driver can marshal. JavaScript objects keep their key order
// as bson.D; Go maps stay maps; Extended JSON wrappers become BSON types.
// A nil or undefined value stays nil.
func toBSON(value any) (any, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case sobek.Value:
		return jsToBSON(v)
	default:
		// Most Go values need nothing; skip the copy for them.
		if !hasExtJSON(value) {
			return value, nil
		}
		return goToBSON(value)
	}
}

// hasExtJSON reports whether a Go value holds an Extended JSON wrapper or a
// script value anywhere inside it.
func hasExtJSON(value any) bool {
	switch v := value.(type) {
	case sobek.Value:
		return true
	case bson.D:
		if len(v) == 1 && isExtJSONKey(v[0].Key) {
			return true
		}
		for _, elem := range v {
			if hasExtJSON(elem.Value) {
				return true
			}
		}
	case bson.M:
		return mapHasExtJSON(v)
	case map[string]any:
		return mapHasExtJSON(v)
	case bson.A:
		return sliceHasExtJSON(v)
	case []any:
		return sliceHasExtJSON(v)
	case []bson.M:
		for _, doc := range v {
			if mapHasExtJSON(doc) {
				return true
			}
		}
	case []bson.D:
		for _, doc := range v {
			if hasExtJSON(doc) {
				return true
			}
		}
	case []map[string]any:
		for _, doc := range v {
			if mapHasExtJSON(doc) {
				return true
			}
		}
	}
	return false
}

func mapHasExtJSON(m map[string]any) bool {
	for key, val := range m {
		if len(m) == 1 && isExtJSONKey(key) {
			return true
		}
		if hasExtJSON(val) {
			return true
		}
	}
	return false
}

func sliceHasExtJSON[S ~[]any](s S) bool {
	for _, val := range s {
		if hasExtJSON(val) {
			return true
		}
	}
	return false
}

func isExtJSONKey(key string) bool {
	_, ok := extJSONKeys[key]
	return ok
}

// isNullish reports whether a value passed from a script is missing, null or
// undefined.
func isNullish(value sobek.Value) bool {
	return value == nil || sobek.IsUndefined(value) || sobek.IsNull(value)
}

func jsToBSON(value sobek.Value) (any, error) {
	if isNullish(value) {
		return nil, nil
	}

	obj, ok := value.(*sobek.Object)
	if !ok {
		// Strings, numbers, booleans, bigints.
		return value.Export(), nil
	}

	switch obj.ExportType() {
	case reflectTypeJSObject:
		keys := obj.Keys()
		doc := make(bson.D, 0, len(keys))
		for _, key := range keys {
			converted, err := jsToBSON(obj.Get(key))
			if err != nil {
				return nil, fmt.Errorf(errFmtField, key, err)
			}
			doc = append(doc, bson.E{Key: key, Value: converted})
		}
		return convertExtJSONDoc(doc)
	case reflectTypeJSArray:
		length := obj.Get("length").ToInteger()
		arr := make(bson.A, 0, length)
		for i := int64(0); i < length; i++ {
			converted, err := jsToBSON(obj.Get(strconv.FormatInt(i, 10)))
			if err != nil {
				return nil, fmt.Errorf(errFmtIndex, i, err)
			}
			arr = append(arr, converted)
		}
		return arr, nil
	default:
		// Dates, Go values handed back to the script, and the like.
		return goToBSON(obj.Export())
	}
}

func goToBSON(value any) (any, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case sobek.Value:
		return jsToBSON(v)
	case bson.D:
		out := make(bson.D, 0, len(v))
		for _, elem := range v {
			converted, err := goToBSON(elem.Value)
			if err != nil {
				return nil, fmt.Errorf(errFmtField, elem.Key, err)
			}
			out = append(out, bson.E{Key: elem.Key, Value: converted})
		}
		return convertExtJSONDoc(out)
	case bson.M:
		out, err := convertMap(v)
		if err != nil {
			return nil, err
		}
		if wrapped, ok, err := convertExtJSONMap(out); ok || err != nil {
			return wrapped, err
		}
		return bson.M(out), nil
	case map[string]any:
		out, err := convertMap(v)
		if err != nil {
			return nil, err
		}
		if wrapped, ok, err := convertExtJSONMap(out); ok || err != nil {
			return wrapped, err
		}
		return out, nil
	case bson.A:
		return convertSlice(v, func(n int) bson.A { return make(bson.A, n) })
	case []any:
		return convertSlice(v, func(n int) []any { return make([]any, n) })
	case []bson.M:
		return convertDocs(v)
	case []bson.D:
		return convertDocs(v)
	case []map[string]any:
		return convertDocs(v)
	default:
		return value, nil
	}
}

func convertMap(in map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(in))
	for key, val := range in {
		converted, err := goToBSON(val)
		if err != nil {
			return nil, fmt.Errorf(errFmtField, key, err)
		}
		out[key] = converted
	}
	return out, nil
}

func convertDocs[T any](in []T) ([]any, error) {
	out := make([]any, len(in))
	for i, doc := range in {
		converted, err := goToBSON(doc)
		if err != nil {
			return nil, fmt.Errorf(errFmtIndex, i, err)
		}
		out[i] = converted
	}
	return out, nil
}

func convertSlice[S ~[]any](in S, alloc func(int) S) (S, error) {
	out := alloc(len(in))
	for i, val := range in {
		converted, err := goToBSON(val)
		if err != nil {
			return nil, fmt.Errorf(errFmtIndex, i, err)
		}
		out[i] = converted
	}
	return out, nil
}

func convertExtJSONMap(m map[string]any) (any, bool, error) {
	if len(m) != 1 {
		return nil, false, nil
	}
	for key, val := range m {
		if !isExtJSONKey(key) {
			return nil, false, nil
		}
		converted, err := parseExtJSONValue(bson.D{{Key: key, Value: val}})
		return converted, true, err
	}
	return nil, false, nil
}

// convertExtJSONDoc returns the BSON value for a single-key Extended JSON
// wrapper such as {"$oid": "..."}, or the document unchanged.
func convertExtJSONDoc(doc bson.D) (any, error) {
	if len(doc) != 1 {
		return doc, nil
	}
	if !isExtJSONKey(doc[0].Key) {
		return doc, nil
	}
	return parseExtJSONValue(doc)
}

func parseExtJSONValue(wrapper bson.D) (any, error) {
	data, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: wrapper}}, false, false)
	if err != nil {
		return nil, fmt.Errorf(errFmtExtJSON, wrapper[0].Key, err)
	}
	var out bson.D
	if err := bson.UnmarshalExtJSON(data, false, &out); err != nil {
		return nil, fmt.Errorf(errFmtExtJSON, wrapper[0].Key, err)
	}
	if len(out) != 1 {
		return nil, fmt.Errorf("invalid extended JSON %s value", wrapper[0].Key)
	}
	// A wrapper the driver didn't recognise comes back as a document again.
	if _, isDoc := out[0].Value.(primitive.D); isDoc {
		return nil, fmt.Errorf("invalid extended JSON %s value: %s", wrapper[0].Key, data)
	}
	return out[0].Value, nil
}

// optionsToMap reads an options object passed from a script. Nested values
// such as a sort spec keep their key order.
func optionsToMap(value sobek.Value) (map[string]any, error) {
	converted, err := toBSON(value)
	if err != nil {
		return nil, err
	}
	switch v := converted.(type) {
	case nil:
		return map[string]any{}, nil
	case bson.D:
		out := make(map[string]any, len(v))
		for _, elem := range v {
			out[elem.Key] = elem.Value
		}
		return out, nil
	case bson.M:
		return v, nil
	case map[string]any:
		return v, nil
	default:
		return nil, fmt.Errorf("options must be an object, got %T", converted)
	}
}
