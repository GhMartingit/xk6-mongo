package xk6_mongo

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/grafana/sobek"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	k6modulesv1 "go.k6.io/k6/js/modules"
	k6modulesv2 "go.k6.io/k6/v2/js/modules"
)

// Register the extension on module initialization, available to
// import from JS as "k6/x/mongo". Registered under both the k6 v1
// and v2 module registries since xk6 links against exactly one of
// them per build; whichever doesn't match the linked k6 core simply
// stays unused.
func init() {
	k6modulesv1.Register("k6/x/mongo", new(Mongo))
	k6modulesv2.Register("k6/x/mongo", new(Mongo))
}

// Mongo is the k6 extension for a Mongo client.
type Mongo struct{}

// Client is the Mongo client wrapper.
type Client struct {
	client         *mongo.Client
	defaultTimeout time.Duration
	retryWrites    bool
	retryReads     bool
}

type UpsertOneModel struct {
	Query  any `json:"query"`
	Update any `json:"update"`
}

// Session wraps a mongo.Session for transaction support.
type Session struct {
	session mongo.Session
	client  *Client
}

const (
	defaultConnectionTimeout = 10 * time.Second
	defaultOperationTimeout  = 30 * time.Second
)

// NewClient represents the Client constructor (i.e. `new mongo.Client()`) and
// returns a new Mongo client object.
// connURI -> mongodb://username:password@address:port/db?connect=direct
func (m *Mongo) NewClient(connURI string) *Client {
	return m.NewClientWithOptions(connURI, nil)
}

func (*Mongo) NewClientWithOptions(connURI string, opts any) *Client {
	log.Print("start creating new client")

	if connURI == "" {
		log.Printf("Error: connection URI cannot be empty")
		return nil
	}

	clientOptions, err := prepareClientOptions(connURI, opts)
	if err != nil {
		log.Printf("Error while preparing client options: %v", err)
		return nil
	}

	// Create context with timeout for connection
	ctx, cancel := context.WithTimeout(context.Background(), defaultConnectionTimeout)
	defer cancel()

	client, err := mongo.Connect(ctx, clientOptions)
	if err != nil {
		log.Printf("Error while establishing a connection to MongoDB: %v", err)
		return nil
	}

	// Verify connection with ping
	if err := client.Ping(ctx, nil); err != nil {
		log.Printf("Error while pinging MongoDB: %v", err)
		// Attempt to disconnect on ping failure
		_ = client.Disconnect(context.Background())
		return nil
	}

	log.Print("created new client and verified connection")

	// Enable retry writes and reads by default (can be overridden in client options)
	retryWrites := true
	retryReads := true

	return &Client{
		client:         client,
		defaultTimeout: defaultOperationTimeout,
		retryWrites:    retryWrites,
		retryReads:     retryReads,
	}
}

// getContext creates a context with the default timeout
func (c *Client) getContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), c.defaultTimeout)
}

// getCollection returns a collection and validates input
func (c *Client) getCollection(database, collection string) (*mongo.Collection, error) {
	if err := validateDatabaseAndCollection(database, collection); err != nil {
		return nil, err
	}
	return c.client.Database(database).Collection(collection), nil
}

// validateDatabaseAndCollection validates database and collection names
func validateDatabaseAndCollection(database, collection string) error {
	if database == "" {
		return errors.New("database name cannot be empty")
	}
	if collection == "" {
		return errors.New("collection name cannot be empty")
	}
	// MongoDB database names cannot contain certain characters
	invalidChars := []string{"/", "\\", ".", "\"", "$", " ", "\x00"}
	for _, char := range invalidChars {
		if strings.Contains(database, char) {
			return fmt.Errorf("database name contains invalid character: %s", char)
		}
	}
	return nil
}

func (c *Client) Insert(database string, collection string, doc any) error {
	if doc == nil {
		return errDocumentNil
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	doc, err = toBSON(doc)
	if err != nil {
		log.Printf(errInsertingDocument, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	_, err = col.InsertOne(ctx, doc)
	if err != nil {
		log.Printf(errInsertingDocument, err)
		return err
	}
	log.Print("Document inserted successfully")
	return nil
}

func (c *Client) InsertMany(database string, collection string, docs []any) error {
	if len(docs) == 0 {
		return errDocsEmpty
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	converted := make([]any, len(docs))
	for i, doc := range docs {
		if converted[i], err = toBSON(doc); err != nil {
			log.Printf(errInsertingDocuments, err)
			return err
		}
	}

	ctx, cancel := c.getContext()
	defer cancel()

	_, err = col.InsertMany(ctx, converted)
	if err != nil {
		log.Printf(errInsertingDocuments, err)
		return err
	}
	return nil
}

func (c *Client) Upsert(database string, collection string, filter any, upsert any) error {
	if filter == nil {
		return errFilterNil
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	opts := options.Update().SetUpsert(true)

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errPerformingUpsert, err)
		return err
	}
	updateDoc, err := prepareUpdateDocument(upsert)
	if err != nil {
		log.Printf(errPreparingUpsertDoc, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	_, err = col.UpdateOne(ctx, filter, updateDoc, opts)
	if err != nil {
		log.Printf(errPerformingUpsert, err)
		return err
	}
	return nil
}

const (
	errDecodingDocuments     = "Error while decoding documents: %v"
	errValidatingCollection  = "Error validating collection: %v"
	errInsertingDocument     = "Error while inserting document: %v"
	errInsertingDocuments    = "Error while inserting multiple documents: %v"
	errFindingDocuments      = "Error while finding documents: %v"
	errFindingDocument       = "Error while finding the document: %v"
	errUpdatingDocument      = "Error while updating the document: %v"
	errUpdatingDocuments     = "Error while updating the documents: %v"
	errReplacingDocument     = "Error while replacing the document: %v"
	errDeletingDocument      = "Error while deleting the document: %v"
	errDeletingDocuments     = "Error while deleting the documents: %v"
	errPerformingUpsert      = "Error while performing upsert: %v"
	errPreparingUpdateDoc    = "Error while preparing update document: %v"
	errPreparingUpsertDoc    = "Error while preparing upsert document: %v"
	errAggregating           = "Error while aggregating: %v"
	errGettingDistinctValues = "Error while getting distinct values: %v"
	errDroppingCollection    = "Error while dropping the collection: %v"
	errCountingDocuments     = "Error while counting documents: %v"
	errFindingAndUpdating    = "Error while finding and updating document: %v"
	errCreatingIndex         = "Error while creating index: %v"
	errDroppingIndex         = "Error while dropping index: %v"
	errListingIndexes        = "Error while listing indexes: %v"
	errWatchingCollection    = "Error while watch collection: %v"
	errStartingSession       = "Error while starting session: %v"
	errDroppingDatabase      = "Error while dropping database: %v"
	errListingCollections    = "Error while listing collections: %v"
)

var (
	errFilterNil      = errors.New("filter cannot be nil")
	errDocumentNil    = errors.New("document cannot be nil")
	errPipelineNil    = errors.New("pipeline cannot be nil")
	errDocsEmpty      = errors.New("documents array cannot be empty")
	errLimitNeg       = errors.New("limit cannot be negative")
	errIndexNameEmpty = errors.New("index name cannot be empty")
	errKeysNil        = errors.New("index keys cannot be nil")
	errDatabaseEmpty  = errors.New("database name cannot be empty")
)

// Find returns documents matching filter. sort is taken as the script's own
// value so that a sort on several fields keeps the order it was written in.
func (c *Client) Find(database string, collection string, filter any, sort sobek.Value, limit int64) ([]bson.M, error) {
	if limit < 0 {
		return nil, errLimitNeg
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errFindingDocuments, err)
		return nil, err
	}
	sortSpec, err := toBSON(sort)
	if err != nil {
		log.Printf(errFindingDocuments, err)
		return nil, err
	}

	opts := options.Find().SetLimit(limit)
	if sortSpec != nil {
		opts.SetSort(sortSpec)
	}
	cur, err := col.Find(ctx, filter, opts)
	if err != nil {
		log.Printf(errFindingDocuments, err)
		return nil, err
	}
	defer cur.Close(ctx)

	var results []bson.M
	if err = cur.All(ctx, &results); err != nil {
		log.Printf(errDecodingDocuments, err)
		return nil, err
	}
	return results, nil
}

// FindWithOptions provides advanced find options including batch size control.
// findOptions is taken as the script's own value so that its sort and
// projection keep the key order they were written in.
func (c *Client) FindWithOptions(database string, collection string, filter any, findOptions sobek.Value) ([]bson.M, error) {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errFindingDocuments, err)
		return nil, err
	}
	findOptionsMap, err := optionsToMap(findOptions)
	if err != nil {
		log.Printf(errFindingDocuments, err)
		return nil, err
	}

	opts := options.Find()

	// Apply options from map
	if limit, ok := findOptionsMap["limit"].(int64); ok && limit > 0 {
		opts.SetLimit(limit)
	}
	if skip, ok := findOptionsMap["skip"].(int64); ok && skip > 0 {
		opts.SetSkip(skip)
	}
	if sort, ok := findOptionsMap["sort"]; ok {
		opts.SetSort(sort)
	}
	if batchSize, ok := findOptionsMap["batch_size"].(int32); ok && batchSize > 0 {
		opts.SetBatchSize(batchSize)
	}
	if projection, ok := findOptionsMap["projection"]; ok {
		opts.SetProjection(projection)
	}
	if hint, ok := findOptionsMap["hint"]; ok {
		opts.SetHint(hint)
	}

	cur, err := col.Find(ctx, filter, opts)
	if err != nil {
		log.Printf(errFindingDocuments, err)
		return nil, err
	}
	defer cur.Close(ctx)

	var results []bson.M
	if err = cur.All(ctx, &results); err != nil {
		log.Printf(errDecodingDocuments, err)
		return nil, err
	}
	return results, nil
}

// Aggregate runs pipeline. The pipeline is taken as the script's own value so
// that stages such as $sort keep the key order they were written in.
func (c *Client) Aggregate(database string, collection string, pipeline sobek.Value) ([]bson.M, error) {
	if isNullish(pipeline) {
		return nil, errPipelineNil
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	stages, err := toBSON(pipeline)
	if err != nil {
		log.Printf(errAggregating, err)
		return nil, err
	}

	cur, err := col.Aggregate(ctx, stages)
	if err != nil {
		log.Printf(errAggregating, err)
		return nil, err
	}
	defer cur.Close(ctx)

	var results []bson.M
	if err = cur.All(ctx, &results); err != nil {
		log.Printf(errDecodingDocuments, err)
		return nil, err
	}
	return results, nil
}

func (c *Client) FindOne(database string, collection string, filter any) (bson.M, error) {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errFindingDocument, err)
		return nil, err
	}

	var result bson.M
	err = col.FindOne(ctx, filter).Decode(&result)
	if err != nil {
		log.Printf(errFindingDocument, err)
		return nil, err
	}

	return result, nil
}

func (c *Client) UpdateOne(database string, collection string, filter any, data any) error {
	if filter == nil {
		return errFilterNil
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errPreparingUpdateDoc, err)
		return err
	}
	update, err := prepareUpdateDocument(data)
	if err != nil {
		log.Printf(errPreparingUpdateDoc, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	_, err = col.UpdateOne(ctx, filter, update)
	if err != nil {
		log.Printf(errUpdatingDocument, err)
		return err
	}

	return nil
}

func (c *Client) UpdateMany(database string, collection string, filter any, data any) error {
	if filter == nil {
		return errFilterNil
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errPreparingUpdateDoc, err)
		return err
	}
	update, err := prepareUpdateDocument(data)
	if err != nil {
		log.Printf(errPreparingUpdateDoc, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	_, err = col.UpdateMany(ctx, filter, update)
	if err != nil {
		log.Printf(errUpdatingDocuments, err)
		return err
	}

	return nil
}

func (c *Client) ReplaceOne(database string, collection string, filter any, replacement any) error {
	if filter == nil {
		return errFilterNil
	}
	if replacement == nil {
		return errors.New("replacement document cannot be nil")
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errReplacingDocument, err)
		return err
	}
	if replacement, err = toBSON(replacement); err != nil {
		log.Printf(errReplacingDocument, err)
		return err
	}

	_, err = col.ReplaceOne(ctx, filter, replacement)
	if err != nil {
		log.Printf(errReplacingDocument, err)
		return err
	}

	return nil
}

func (c *Client) FindAll(database string, collection string) ([]bson.M, error) {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	// Use an empty filter to match all documents
	cur, err := col.Find(ctx, bson.D{})
	if err != nil {
		log.Printf(errFindingDocuments, err)
		return nil, err
	}
	defer cur.Close(ctx)

	var results []bson.M
	if err = cur.All(ctx, &results); err != nil {
		log.Printf(errDecodingDocuments, err)
		return nil, err
	}

	return results, nil
}

func (c *Client) DeleteOne(database string, collection string, filter any) error {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errDeletingDocument, err)
		return err
	}

	_, err = col.DeleteOne(ctx, filter)
	if err != nil {
		log.Printf(errDeletingDocument, err)
		return err
	}

	return nil
}

func (c *Client) DeleteMany(database string, collection string, filter any) error {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errDeletingDocuments, err)
		return err
	}

	_, err = col.DeleteMany(ctx, filter)
	if err != nil {
		log.Printf(errDeletingDocuments, err)
		return err
	}

	return nil
}

func (c *Client) Distinct(database string, collection string, field string, filter any) ([]any, error) {
	if field == "" {
		return nil, errors.New("field name cannot be empty")
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errGettingDistinctValues, err)
		return nil, err
	}

	result, err := col.Distinct(ctx, field, filter)
	if err != nil {
		log.Printf(errGettingDistinctValues, err)
		return nil, err
	}

	return result, nil
}

func (c *Client) DropCollection(database string, collection string) error {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	err = col.Drop(ctx)
	if err != nil {
		log.Printf(errDroppingCollection, err)
		return err
	}

	return nil
}

func (c *Client) CountDocuments(database string, collection string, filter any) (int64, error) {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return 0, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errCountingDocuments, err)
		return 0, err
	}

	count, err := col.CountDocuments(ctx, filter)
	if err != nil {
		log.Printf(errCountingDocuments, err)
		return 0, err
	}
	return count, nil
}

func (c *Client) FindOneAndUpdate(database string, collection string, filter any, update any) (bson.M, error) {
	if filter == nil {
		return nil, errFilterNil
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	if filter, err = toBSON(filter); err != nil {
		log.Printf(errFindingAndUpdating, err)
		return nil, err
	}
	if update, err = toBSON(update); err != nil {
		log.Printf(errFindingAndUpdating, err)
		return nil, err
	}

	opts := options.FindOneAndUpdate().SetReturnDocument(options.After)
	var out bson.M
	err = col.FindOneAndUpdate(ctx, filter, update, opts).Decode(&out)
	if err != nil {
		log.Printf(errFindingAndUpdating, err)
		return nil, err
	}
	return out, nil
}

func (c *Client) Disconnect() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := c.client.Disconnect(ctx)
	if err != nil {
		log.Printf("Error while disconnecting from the database: %v", err)
		return err
	}

	return nil
}

// BulkWrite executes multiple write operations in a single call
func (c *Client) BulkWrite(database string, collection string, operations []mongo.WriteModel) (int64, int64, error) {
	if len(operations) == 0 {
		return 0, 0, errors.New("operations array cannot be empty")
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return 0, 0, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	result, err := col.BulkWrite(ctx, operations)
	if err != nil {
		log.Printf("Error while performing bulk write: %v", err)
		return 0, 0, err
	}

	return result.InsertedCount, result.ModifiedCount, nil
}

// CreateIndex creates an index on a collection and returns the index name.
// keys is taken as the script's own value so that a compound index keeps the
// field order it was written in.
func (c *Client) CreateIndex(database string, collection string, keys sobek.Value, indexOptions map[string]any) (string, error) {
	if isNullish(keys) {
		return "", errKeysNil
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return "", err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	opts := options.Index()
	if indexOptions != nil {
		if unique, ok := indexOptions["unique"].(bool); ok {
			opts.SetUnique(unique)
		}
		if name, ok := indexOptions["name"].(string); ok {
			opts.SetName(name)
		}
		if sparse, ok := indexOptions["sparse"].(bool); ok {
			opts.SetSparse(sparse)
		}
		if expireAfterSeconds, ok := indexOptions["expire_after_seconds"].(int32); ok {
			opts.SetExpireAfterSeconds(expireAfterSeconds)
		}
	}

	indexKeys, err := toBSON(keys)
	if err != nil {
		log.Printf(errCreatingIndex, err)
		return "", err
	}

	model := mongo.IndexModel{
		Keys:    indexKeys,
		Options: opts,
	}

	name, err := col.Indexes().CreateOne(ctx, model)
	if err != nil {
		log.Printf(errCreatingIndex, err)
		return "", err
	}
	log.Printf("Index created successfully: %s", name)
	return name, nil
}

// DropIndex drops an index from a collection by name.
func (c *Client) DropIndex(database string, collection string, name string) error {
	if name == "" {
		return errIndexNameEmpty
	}

	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	_, err = col.Indexes().DropOne(ctx, name)
	if err != nil {
		log.Printf(errDroppingIndex, err)
		return err
	}
	log.Printf("Index dropped successfully: %s", name)
	return nil
}

// ListIndexes returns all indexes on a collection.
func (c *Client) ListIndexes(database string, collection string) ([]bson.M, error) {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	ctx, cancel := c.getContext()
	defer cancel()

	cursor, err := col.Indexes().List(ctx)
	if err != nil {
		log.Printf(errListingIndexes, err)
		return nil, err
	}
	defer cursor.Close(ctx)

	var results []bson.M
	if err = cursor.All(ctx, &results); err != nil {
		log.Printf(errDecodingDocuments, err)
		return nil, err
	}
	return results, nil
}

// Watch opens a change stream on a collection and collects events for the specified duration.
// Change streams require a MongoDB replica set or sharded cluster.
func (c *Client) Watch(database string, collection string, pipeline sobek.Value, durationMs int64) ([]bson.M, error) {
	col, err := c.getCollection(database, collection)
	if err != nil {
		log.Printf(errValidatingCollection, err)
		return nil, err
	}

	stages, err := toBSON(pipeline)
	if err != nil {
		log.Printf(errWatchingCollection, err)
		return nil, err
	}
	if stages == nil {
		stages = bson.A{}
	}

	watchDuration := time.Duration(durationMs) * time.Millisecond
	if watchDuration <= 0 {
		watchDuration = 5 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), watchDuration)
	defer cancel()

	cs, err := col.Watch(ctx, stages)
	if err != nil {
		log.Printf(errWatchingCollection, err)
		return nil, err
	}
	defer cs.Close(ctx)

	var results []bson.M
	for cs.Next(ctx) {
		var event bson.M
		if err := cs.Decode(&event); err != nil {
			continue
		}
		results = append(results, event)
	}

	return results, nil
}

// StartSession creates a new session for transaction support.
func (c *Client) StartSession() (*Session, error) {
	session, err := c.client.StartSession()
	if err != nil {
		log.Printf(errStartingSession, err)
		return nil, err
	}
	return &Session{session: session, client: c}, nil
}

// StartTransaction starts a new transaction on the session.
func (s *Session) StartTransaction() error {
	return s.session.StartTransaction()
}

// CommitTransaction commits the active transaction.
func (s *Session) CommitTransaction() error {
	ctx, cancel := s.client.getContext()
	defer cancel()
	return s.session.CommitTransaction(ctx)
}

// AbortTransaction aborts the active transaction.
func (s *Session) AbortTransaction() error {
	ctx, cancel := s.client.getContext()
	defer cancel()
	return s.session.AbortTransaction(ctx)
}

// EndSession ends the session and releases resources.
func (s *Session) EndSession() {
	s.session.EndSession(context.Background())
}

// Insert inserts a document within the session's transaction context.
func (s *Session) Insert(database string, collection string, doc any) error {
	if doc == nil {
		return errDocumentNil
	}
	col, err := s.client.getCollection(database, collection)
	if err != nil {
		return err
	}
	if doc, err = toBSON(doc); err != nil {
		return err
	}
	ctx, cancel := s.client.getContext()
	defer cancel()
	return mongo.WithSession(ctx, s.session, func(sc mongo.SessionContext) error {
		_, err := col.InsertOne(sc, doc)
		return err
	})
}

// FindOne finds a single document within the session's transaction context.
func (s *Session) FindOne(database string, collection string, filter any) (bson.M, error) {
	col, err := s.client.getCollection(database, collection)
	if err != nil {
		return nil, err
	}
	if filter, err = toBSON(filter); err != nil {
		return nil, err
	}
	ctx, cancel := s.client.getContext()
	defer cancel()
	var result bson.M
	err = mongo.WithSession(ctx, s.session, func(sc mongo.SessionContext) error {
		return col.FindOne(sc, filter).Decode(&result)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UpdateOne updates a single document within the session's transaction context.
func (s *Session) UpdateOne(database string, collection string, filter any, data any) error {
	if filter == nil {
		return errFilterNil
	}
	col, err := s.client.getCollection(database, collection)
	if err != nil {
		return err
	}
	if filter, err = toBSON(filter); err != nil {
		return err
	}
	update, err := prepareUpdateDocument(data)
	if err != nil {
		return err
	}
	ctx, cancel := s.client.getContext()
	defer cancel()
	return mongo.WithSession(ctx, s.session, func(sc mongo.SessionContext) error {
		_, err := col.UpdateOne(sc, filter, update)
		return err
	})
}

// DeleteOne deletes a single document within the session's transaction context.
func (s *Session) DeleteOne(database string, collection string, filter any) error {
	col, err := s.client.getCollection(database, collection)
	if err != nil {
		return err
	}
	if filter, err = toBSON(filter); err != nil {
		return err
	}
	ctx, cancel := s.client.getContext()
	defer cancel()
	return mongo.WithSession(ctx, s.session, func(sc mongo.SessionContext) error {
		_, err := col.DeleteOne(sc, filter)
		return err
	})
}

// DropDatabase drops an entire database.
func (c *Client) DropDatabase(database string) error {
	if database == "" {
		return errDatabaseEmpty
	}

	ctx, cancel := c.getContext()
	defer cancel()

	err := c.client.Database(database).Drop(ctx)
	if err != nil {
		log.Printf(errDroppingDatabase, err)
		return err
	}
	log.Printf("Database dropped successfully: %s", database)
	return nil
}

// ListCollections returns all collections in a database.
func (c *Client) ListCollections(database string) ([]bson.M, error) {
	if database == "" {
		return nil, errDatabaseEmpty
	}

	ctx, cancel := c.getContext()
	defer cancel()

	cursor, err := c.client.Database(database).ListCollections(ctx, bson.D{})
	if err != nil {
		log.Printf(errListingCollections, err)
		return nil, err
	}
	defer cursor.Close(ctx)

	var results []bson.M
	if err = cursor.All(ctx, &results); err != nil {
		log.Printf(errDecodingDocuments, err)
		return nil, err
	}
	return results, nil
}

func prepareClientOptions(connURI string, opts any) (*options.ClientOptions, error) {
	switch v := opts.(type) {
	case nil:
		return options.Client().ApplyURI(connURI), nil
	case *options.ClientOptions:
		if v == nil {
			return nil, fmt.Errorf("client options cannot be nil")
		}
		v.ApplyURI(connURI)
		return v, nil
	case map[string]any:
		return clientOptionsFromMap(connURI, v)
	case bson.M:
		return clientOptionsFromMap(connURI, map[string]any(v))
	default:
		return nil, fmt.Errorf("unsupported client options type %T", opts)
	}
}

func clientOptionsFromMap(connURI string, raw map[string]any) (*options.ClientOptions, error) {
	normalized := normalizeKeys(raw)
	clientOptions := options.Client().ApplyURI(connURI)

	bsonBytes, err := bson.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal client options: %w", err)
	}

	if err := bson.Unmarshal(bsonBytes, clientOptions); err != nil {
		return nil, fmt.Errorf("failed to unmarshal client options: %w", err)
	}

	return clientOptions, nil
}

func normalizeKeys(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, val := range v {
			out[toPascalCase(key)] = normalizeKeys(val)
		}
		return out
	case bson.M:
		out := make(map[string]any, len(v))
		for key, val := range v {
			out[toPascalCase(key)] = normalizeKeys(val)
		}
		return out
	case []any:
		for i, val := range v {
			v[i] = normalizeKeys(val)
		}
		return v
	default:
		return value
	}
}

var knownAcronyms = map[string]string{
	"api":  "API",
	"id":   "ID",
	"uri":  "URI",
	"tls":  "TLS",
	"ocsp": "OCSP",
}

func toPascalCase(input string) string {
	if input == "" {
		return ""
	}
	segments := strings.FieldsFunc(input, func(r rune) bool {
		switch r {
		case '_', '-', ' ':
			return true
		default:
			return false
		}
	})
	for i, segment := range segments {
		lowerSegment := strings.ToLower(segment)
		if replacement, ok := knownAcronyms[lowerSegment]; ok {
			segments[i] = replacement
			continue
		}
		if len(segment) == 0 {
			continue
		}
		runes := []rune(strings.ToLower(segment))
		runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
		segments[i] = string(runes)
	}
	return strings.Join(segments, "")
}

const setOperator = "$set"

func prepareUpdateDocument(data any) (any, error) {
	if data == nil {
		return nil, fmt.Errorf("update document cannot be nil")
	}

	data, err := toBSON(data)
	if err != nil {
		return nil, err
	}

	if isPipelineUpdate(data) || updateDocumentHasOperator(data) {
		return data, nil
	}

	switch doc := data.(type) {
	case bson.D:
		return bson.D{{Key: setOperator, Value: doc}}, nil
	case bson.M:
		return bson.M{setOperator: doc}, nil
	case map[string]any:
		return bson.M{setOperator: doc}, nil
	case bson.A:
		return bson.M{setOperator: doc}, nil
	default:
		bytes, err := bson.Marshal(doc)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal update document: %w", err)
		}
		var generic bson.M
		if err := bson.Unmarshal(bytes, &generic); err != nil {
			return nil, fmt.Errorf("failed to unmarshal update document: %w", err)
		}
		return bson.M{setOperator: generic}, nil
	}
}

func updateDocumentHasOperator(doc any) bool {
	switch value := doc.(type) {
	case bson.D:
		return hasOperatorInKeysD(value)
	case bson.M:
		return hasOperatorInKeysM(value)
	case map[string]any:
		return hasOperatorInKeysMap(value)
	}
	return false
}

func hasOperatorInKeysD(d bson.D) bool {
	for _, elem := range d {
		if strings.HasPrefix(elem.Key, "$") {
			return true
		}
	}
	return false
}

func hasOperatorInKeysM(m bson.M) bool {
	for key := range m {
		if strings.HasPrefix(key, "$") {
			return true
		}
	}
	return false
}

func hasOperatorInKeysMap(m map[string]any) bool {
	for key := range m {
		if strings.HasPrefix(key, "$") {
			return true
		}
	}
	return false
}

func isPipelineUpdate(doc any) bool {
	switch doc.(type) {
	case []bson.D, []bson.M, []any, bson.A:
		return true
	}
	return false
}
