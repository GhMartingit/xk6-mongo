package xk6_mongo

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/grafana/sobek"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// jsValue wraps a Go value the way a script would hand it over.
func jsValue(v any) sobek.Value {
	if v == nil {
		return nil
	}
	return sobek.New().ToValue(v)
}

// jsArgs runs a script that calls capture(filter, sort) and returns what the
// extension receives, with the same parameter types Find uses: filter as any
// (exported by k6 to a Go map) and sort as the raw sobek.Value.
func jsArgs(t *testing.T, script string) (any, sobek.Value) {
	t.Helper()
	rt := sobek.New()
	var filter any
	var sort sobek.Value
	if err := rt.Set("capture", func(f any, s sobek.Value) { filter, sort = f, s }); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RunString(script); err != nil {
		t.Fatalf("script failed: %v", err)
	}
	return filter, sort
}

// jsEval evaluates a JS expression and returns it as the raw sobek.Value.
func jsEval(t *testing.T, expr string) sobek.Value {
	t.Helper()
	v, err := sobek.New().RunString("(" + expr + ")")
	if err != nil {
		t.Fatalf("script failed: %v", err)
	}
	return v
}

func mustToBSON(t *testing.T, v any) any {
	t.Helper()
	out, err := toBSON(v)
	if err != nil {
		t.Fatalf("toBSON: %v", err)
	}
	return out
}

func marshalRaw(t *testing.T, v any) bson.Raw {
	t.Helper()
	data, err := bson.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}

func TestIssue71OIDFilterFromScript(t *testing.T) {
	filter, _ := jsArgs(t, `capture({ _id: { "$oid": "665f1c2e9b1e8a3d4c5b6a7f" } })`)

	converted := mustToBSON(t, filter)
	raw := marshalRaw(t, converted)

	idVal := raw.Lookup("_id")
	if idVal.Type != bson.TypeObjectID {
		t.Fatalf("_id should reach the server as an ObjectId, got BSON type %s (%s)", idVal.Type, raw)
	}
	want, _ := primitive.ObjectIDFromHex("665f1c2e9b1e8a3d4c5b6a7f")
	if idVal.ObjectID() != want {
		t.Fatalf("got ObjectId %s, want %s", idVal.ObjectID().Hex(), want.Hex())
	}
}

func TestIssue71OIDInsideOperators(t *testing.T) {
	filter, _ := jsArgs(t, `capture({ _id: { "$in": [ { "$oid": "665f1c2e9b1e8a3d4c5b6a7f" }, { "$oid": "665f1c2e9b1e8a3d4c5b6a80" } ] } })`)

	raw := marshalRaw(t, mustToBSON(t, filter))
	values, err := raw.Lookup("_id", "$in").Array().Values()
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 2 {
		t.Fatalf("expected 2 values, got %d", len(values))
	}
	for i, v := range values {
		if v.Type != bson.TypeObjectID {
			t.Errorf("value %d: expected ObjectId, got %s", i, v.Type)
		}
	}
}

func TestIssue71MultiFieldSortKeepsOrder(t *testing.T) {
	// Enough keys that a Go map would shuffle them within a few runs.
	want := []string{"createdAt", "total", "zeta", "alpha", "mid", "beta", "omega", "gamma"}
	for i := 0; i < 50; i++ {
		_, sort := jsArgs(t, `capture({}, { createdAt: -1, total: 1, zeta: 1, alpha: -1, mid: 1, beta: 1, omega: -1, gamma: 1 })`)
		converted := mustToBSON(t, sort)
		doc, ok := converted.(bson.D)
		if !ok {
			t.Fatalf("sort should be a bson.D, got %T", converted)
		}
		got := make([]string, len(doc))
		for j, e := range doc {
			got[j] = e.Key
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d: sort keys %v, want %v", i, got, want)
		}
		if doc[0].Value != int64(-1) || doc[1].Value != int64(1) {
			t.Fatalf("sort directions changed: %v", doc)
		}
	}
}

func TestIssue71AggregateSortStageKeepsOrder(t *testing.T) {
	pipeline := jsEval(t, `[
		{ $match: { customer: { "$oid": "665f1c2e9b1e8a3d4c5b6a7f" } } },
		{ $sort: { createdAt: -1, total: 1, zeta: 1, alpha: -1, mid: 1 } },
		{ $limit: 10 }
	]`)

	for i := 0; i < 50; i++ {
		converted := mustToBSON(t, pipeline)
		stages, ok := converted.(bson.A)
		if !ok || len(stages) != 3 {
			t.Fatalf("pipeline should be a bson.A of 3 stages, got %T %v", converted, converted)
		}

		match := marshalRaw(t, stages[0])
		if typ := match.Lookup("$match", "customer").Type; typ != bson.TypeObjectID {
			t.Fatalf("$match customer should be an ObjectId, got %s", typ)
		}

		sortStage := stages[1].(bson.D)
		sortSpec := sortStage[0].Value.(bson.D)
		var keys []string
		for _, e := range sortSpec {
			keys = append(keys, e.Key)
		}
		if want := []string{"createdAt", "total", "zeta", "alpha", "mid"}; !reflect.DeepEqual(keys, want) {
			t.Fatalf("run %d: $sort keys %v, want %v", i, keys, want)
		}
	}
}

func TestExtendedJSONTypes(t *testing.T) {
	filter, _ := jsArgs(t, `capture({
		at: { "$date": "2024-01-02T03:04:05Z" },
		atMs: { "$date": 1704164645000 },
		atLong: { "$date": { "$numberLong": "1704164645000" } },
		count: { "$numberLong": "9007199254740993" },
		price: { "$numberDecimal": "19.99" },
		small: { "$numberInt": "7" },
		ts: { "$timestamp": { t: 1704164645, i: 1 } },
		low: { "$minKey": 1 }
	})`)

	raw := marshalRaw(t, mustToBSON(t, filter))
	wantTime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)

	for _, key := range []string{"at", "atMs", "atLong"} {
		v := raw.Lookup(key)
		if v.Type != bson.TypeDateTime {
			t.Errorf("%s: expected datetime, got %s", key, v.Type)
			continue
		}
		if got := v.Time().UTC(); !got.Equal(wantTime) {
			t.Errorf("%s: got %s, want %s", key, got, wantTime)
		}
	}
	if v := raw.Lookup("count"); v.Type != bson.TypeInt64 || v.Int64() != 9007199254740993 {
		t.Errorf("count: got %s %v", v.Type, v)
	}
	if v := raw.Lookup("price"); v.Type != bson.TypeDecimal128 || v.Decimal128().String() != "19.99" {
		t.Errorf("price: got %s %v", v.Type, v)
	}
	if v := raw.Lookup("small"); v.Type != bson.TypeInt32 || v.Int32() != 7 {
		t.Errorf("small: got %s %v", v.Type, v)
	}
	if v := raw.Lookup("ts"); v.Type != bson.TypeTimestamp {
		t.Errorf("ts: got %s", v.Type)
	}
	if v := raw.Lookup("low"); v.Type != bson.TypeMinKey {
		t.Errorf("low: got %s", v.Type)
	}
}

func TestInvalidOIDIsAnError(t *testing.T) {
	filter, _ := jsArgs(t, `capture({ _id: { "$oid": "not-an-object-id" } })`)
	_, err := toBSON(filter)
	if err == nil || !strings.Contains(err.Error(), "$oid") {
		t.Fatalf("expected an error naming $oid, got %v", err)
	}
}

func TestOperatorsAndPlainValuesUnchanged(t *testing.T) {
	filter, _ := jsArgs(t, `capture({
		name: { $regex: "^a", $options: "i" },
		age: { $gt: 18, $lte: 65 },
		tags: { $in: ["a", "b"] },
		nested: { deep: { value: 1.5 } },
		flag: true,
		nothing: null
	})`)

	raw := marshalRaw(t, mustToBSON(t, filter))
	if v := raw.Lookup("name", "$regex"); v.Type != bson.TypeString || v.StringValue() != "^a" {
		t.Errorf("$regex changed: %s", raw)
	}
	if v := raw.Lookup("age", "$gt"); v.Type != bson.TypeInt64 || v.Int64() != 18 {
		t.Errorf("$gt changed: %s %v", v.Type, v)
	}
	if v := raw.Lookup("nested", "deep", "value"); v.Type != bson.TypeDouble || v.Double() != 1.5 {
		t.Errorf("nested value changed: %s %v", v.Type, v)
	}
	if v := raw.Lookup("flag"); v.Type != bson.TypeBoolean || !v.Boolean() {
		t.Errorf("flag changed: %s", v.Type)
	}
	if v := raw.Lookup("nothing"); v.Type != bson.TypeNull {
		t.Errorf("null changed: %s", v.Type)
	}
	tags, err := raw.Lookup("tags", "$in").Array().Values()
	if err != nil || len(tags) != 2 {
		t.Errorf("tags changed: %v %v", tags, err)
	}
}

func TestJSDateBecomesDateTime(t *testing.T) {
	sort := jsEval(t, `{ at: new Date(Date.UTC(2024, 0, 2, 3, 4, 5)) }`)
	raw := marshalRaw(t, mustToBSON(t, sort))
	if v := raw.Lookup("at"); v.Type != bson.TypeDateTime {
		t.Fatalf("expected datetime, got %s", v.Type)
	}
}

func TestNullishValues(t *testing.T) {
	for _, v := range []sobek.Value{nil, sobek.Undefined(), sobek.Null()} {
		out, err := toBSON(v)
		if err != nil || out != nil {
			t.Errorf("toBSON(%v) = %v, %v; want nil, nil", v, out, err)
		}
	}
	if !isNullish(nil) || !isNullish(sobek.Undefined()) || !isNullish(sobek.Null()) {
		t.Error("isNullish should be true for nil, undefined and null")
	}
	if isNullish(jsEval(t, `{}`)) {
		t.Error("isNullish should be false for an object")
	}
}

func TestGoValuesFromGoCallers(t *testing.T) {
	// bson.M keeps its type and gains ObjectIds.
	m := mustToBSON(t, bson.M{"_id": bson.M{"$oid": "665f1c2e9b1e8a3d4c5b6a7f"}, "n": 1})
	if _, ok := m.(bson.M); !ok {
		t.Fatalf("bson.M should stay bson.M, got %T", m)
	}
	if typ := marshalRaw(t, m).Lookup("_id").Type; typ != bson.TypeObjectID {
		t.Errorf("bson.M $oid: got %s", typ)
	}

	// map[string]any keeps its type.
	plain := mustToBSON(t, map[string]any{"a": []any{map[string]any{"$oid": "665f1c2e9b1e8a3d4c5b6a7f"}}})
	if _, ok := plain.(map[string]any); !ok {
		t.Fatalf("map should stay a map, got %T", plain)
	}

	// bson.D keeps its order.
	d := mustToBSON(t, bson.D{{Key: "b", Value: 1}, {Key: "a", Value: -1}}).(bson.D)
	if d[0].Key != "b" || d[1].Key != "a" {
		t.Errorf("bson.D order changed: %v", d)
	}

	// Typed values pass through.
	oid := primitive.NewObjectID()
	if out := mustToBSON(t, oid); out != oid {
		t.Errorf("ObjectID changed: %v", out)
	}

	// Go values wrapped for a script are read back as Go values.
	wrapped := mustToBSON(t, jsValue([]any{bson.M{"$sort": bson.D{{Key: "x", Value: 1}, {Key: "y", Value: -1}}}}))
	stages, ok := wrapped.(bson.A)
	if !ok || len(stages) != 1 {
		t.Fatalf("wrapped pipeline: got %T %v", wrapped, wrapped)
	}
}

func TestOptionsToMapKeepsSortOrder(t *testing.T) {
	opts, err := optionsToMap(jsEval(t, `{ limit: 5, sort: { createdAt: -1, total: 1, zeta: 1, alpha: 1 }, projection: { _id: 0 } }`))
	if err != nil {
		t.Fatal(err)
	}
	if opts["limit"] != int64(5) {
		t.Errorf("limit: got %T %v", opts["limit"], opts["limit"])
	}
	sort, ok := opts["sort"].(bson.D)
	if !ok {
		t.Fatalf("sort should be bson.D, got %T", opts["sort"])
	}
	var keys []string
	for _, e := range sort {
		keys = append(keys, e.Key)
	}
	if want := []string{"createdAt", "total", "zeta", "alpha"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("sort keys %v, want %v", keys, want)
	}

	empty, err := optionsToMap(nil)
	if err != nil || len(empty) != 0 {
		t.Errorf("nil options: %v %v", empty, err)
	}
	if _, err := optionsToMap(jsEval(t, `"nope"`)); err == nil {
		t.Error("a string should not be accepted as options")
	}
}

func TestUpdateDocumentReadsExtendedJSON(t *testing.T) {
	filter, _ := jsArgs(t, `capture({ owner: { "$oid": "665f1c2e9b1e8a3d4c5b6a7f" } })`)
	update, err := prepareUpdateDocument(filter)
	if err != nil {
		t.Fatal(err)
	}
	raw := marshalRaw(t, update)
	if typ := raw.Lookup("$set", "owner").Type; typ != bson.TypeObjectID {
		t.Fatalf("$set owner should be an ObjectId, got %s (%s)", typ, raw)
	}
}

func TestPlainGoValuesAreNotCopied(t *testing.T) {
	in := map[string]any{"a": 1, "b": []any{map[string]any{"c": "d"}}}
	out := mustToBSON(t, in)
	if reflect.ValueOf(out).Pointer() != reflect.ValueOf(in).Pointer() {
		t.Error("a map with nothing to convert should be passed through as is")
	}
	if !hasExtJSON(map[string]any{"a": []any{bson.D{{Key: "$date", Value: "2024-01-01T00:00:00Z"}}}}) {
		t.Error("hasExtJSON should find a nested wrapper")
	}
	if hasExtJSON(bson.D{{Key: "$gt", Value: 1}}) {
		t.Error("$gt is an operator, not an Extended JSON wrapper")
	}
}

// TestScriptCallsReachNewSignatures checks that a script can still call the
// methods whose parameters are now sobek.Value, with arguments given or left out.
func TestScriptCallsReachNewSignatures(t *testing.T) {
	rt := sobek.New()
	rt.SetFieldNameMapper(sobek.UncapFieldNameMapper())
	if err := rt.Set("client", &Client{}); err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{
		`client.find("db", "col", {}, { createdAt: -1, total: 1 }, -1)`,
		`client.find("db", "col", {}, undefined, -1)`,
		`client.find("db", "col", {}, null, -1)`,
	} {
		if _, err := rt.RunString(script); err == nil || !strings.Contains(err.Error(), errLimitNeg.Error()) {
			t.Errorf("%s: expected %q, got %v", script, errLimitNeg, err)
		}
	}
	if _, err := rt.RunString(`client.aggregate("db", "col", null)`); err == nil || !strings.Contains(err.Error(), errPipelineNil.Error()) {
		t.Errorf("aggregate(null): expected %q, got %v", errPipelineNil, err)
	}
	if _, err := rt.RunString(`client.createIndex("db", "col", undefined, null)`); err == nil || !strings.Contains(err.Error(), errKeysNil.Error()) {
		t.Errorf("createIndex(undefined): expected %q, got %v", errKeysNil, err)
	}
}

// TestIssue71AgainstMongoDB runs both cases from the issue against a real
// server. It runs in CI, where MONGODB_URI is set.
func TestIssue71AgainstMongoDB(t *testing.T) {
	uri := os.Getenv("MONGODB_URI")
	if uri == "" {
		t.Skip("MONGODB_URI not set")
	}

	client := new(Mongo).NewClient(uri)
	if client == nil {
		t.Fatal("failed to create client")
	}
	defer func() { _ = client.Disconnect() }()

	db, col := "issue71db", "orders"
	_ = client.DropCollection(db, col)
	defer func() { _ = client.DropDatabase(db) }()

	oid, _ := primitive.ObjectIDFromHex("665f1c2e9b1e8a3d4c5b6a7f")
	docs := []any{
		bson.M{"_id": oid, "createdAt": 2, "total": 30},
		bson.M{"_id": primitive.NewObjectID(), "createdAt": 2, "total": 10},
		bson.M{"_id": primitive.NewObjectID(), "createdAt": 1, "total": 5},
		bson.M{"_id": primitive.NewObjectID(), "createdAt": 3, "total": 20},
	}
	if err := client.InsertMany(db, col, docs); err != nil {
		t.Fatalf("insert: %v", err)
	}

	t.Run("find by $oid", func(t *testing.T) {
		filter, _ := jsArgs(t, `capture({ _id: { "$oid": "665f1c2e9b1e8a3d4c5b6a7f" } })`)
		results, err := client.Find(db, col, filter, nil, 0)
		if err != nil {
			t.Fatalf("find: %v", err)
		}
		if len(results) != 1 || results[0]["_id"] != oid {
			t.Fatalf("expected the one order with that ObjectId, got %v", results)
		}
	})

	wantTotals := []int64{20, 10, 30, 5} // createdAt desc, then total asc

	t.Run("find with multi-field sort", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			filter, sort := jsArgs(t, `capture({}, { createdAt: -1, total: 1 })`)
			results, err := client.Find(db, col, filter, sort, 0)
			if err != nil {
				t.Fatalf("find: %v", err)
			}
			assertTotals(t, results, wantTotals)
		}
	})

	t.Run("aggregate with multi-field $sort", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			pipeline := jsEval(t, `[ { $sort: { createdAt: -1, total: 1 } } ]`)
			results, err := client.Aggregate(db, col, pipeline)
			if err != nil {
				t.Fatalf("aggregate: %v", err)
			}
			assertTotals(t, results, wantTotals)
		}
	})
}

func assertTotals(t *testing.T, results []bson.M, want []int64) {
	t.Helper()
	if len(results) != len(want) {
		t.Fatalf("got %d results, want %d", len(results), len(want))
	}
	for i, doc := range results {
		var got int64
		switch v := doc["total"].(type) {
		case int32:
			got = int64(v)
		case int64:
			got = v
		}
		if got != want[i] {
			t.Fatalf("result %d has total %v, want %d (order %v)", i, doc["total"], want[i], results)
		}
	}
}
