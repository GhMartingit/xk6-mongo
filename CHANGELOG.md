# Changelog

All notable changes to this project will be documented in this file.

## [Unreleased]

## [1.4.1] - 2027-01-01

### Fixed
- **Extended JSON in filters and documents** ([#71](https://github.com/GhMartingit/xk6-mongo/issues/71)): `{ "$oid": … }`, `{ "$date": … }`, `{ "$numberLong": … }` and the other canonical Extended JSON wrappers are now sent as their BSON types instead of as a sub-document with a field named `$oid`. An invalid value, such as a malformed ObjectId, now returns an error.
- **Key order in sorts, pipelines and index keys** ([#71](https://github.com/GhMartingit/xk6-mongo/issues/71)): the sort argument of `find`, the options of `findWithOptions`, the pipelines of `aggregate` and `watch`, and the keys of `createIndex` now keep the key order of the JavaScript object, so multi-field sorts, `$sort` stages and compound indexes are no longer shuffled.

### Changed
- **Dependency refresh**: `go.mongodb.org/mongo-driver` v1.17.9 → v1.17.10. k6 stays on v1.8.2 and v2.3.0: k6 v1.8.3 needs a newer `sobek` that k6 v2.3.0 doesn't compile with, and k6 v2.4.0 needs a newer `chromedp/cdproto` that k6 v1.8.3's browser module doesn't compile with, so neither new k6 release can be combined with the other major version this extension also supports.

### Security
- **Dependency bumps for the vulnerability scan**: `golang.org/x/net` v0.60.0 → v0.65.0 (GO-2026-7051, excessive CPU in IDNA processing) and `github.com/klauspost/compress` v1.20.0 → v1.20.5 (GO-2026-6865, panic on two-block frames). Both are indirect dependencies reached through the MongoDB driver. `go mod tidy` also moved `golang.org/x/crypto`, `sync`, `sys` and `text` to the versions `x/net` needs.

## [1.4.0] - 2026-10-13

### Added
- **k6 v2 support**: the extension now registers under both the k6 v1 (`go.k6.io/k6`) and k6 v2 (`go.k6.io/k6/v2`) module systems, so a single codebase works with `xk6 build` against either major version.
- **E2E CI coverage**: a dedicated CI job builds the extension with `xk6` against both k6 v1 and v2 and runs a real script against a live MongoDB, verifying the extension actually works at runtime rather than just that it builds.

## [1.3.0] - 2026-10-13

### Added

#### Connection Management
- **Connection verification with ping**: Clients now verify MongoDB connection with a ping during initialization
- **Connection timeout**: 10-second timeout for connection establishment
- **Operation timeout**: 30-second default timeout for all database operations
- **Graceful disconnection**: Proper timeout handling during disconnect

#### Input Validation
- Database and collection name validation (checks for invalid characters)
- Nil/empty input validation for all operations:
  - Documents cannot be nil
  - Filters cannot be nil for update/delete operations
  - Document arrays cannot be empty
  - Pipeline cannot be nil for aggregations
  - Limit cannot be negative for find operations
  - Field names cannot be empty for distinct operations

#### New Operations
- **BulkWrite**: Execute multiple write operations (inserts, updates, deletes) in a single call
- **FindWithOptions**: Advanced find with support for:
  - Batch size control
  - Projection (select specific fields)
  - Skip (pagination)
  - Limit and sort
  - Index hint specification
- **ReplaceOne**: Replace a single document entirely (replaces all fields, unlike UpdateOne which only modifies specific fields)

#### Error Handling
- Consistent error message constants
- Structured error variables for common validation errors
- Better error logging throughout

#### Testing
- Comprehensive validation test suite (`validation_test.go`)
- Tests for all input validation scenarios
- Tests for utility functions (toPascalCase, validateDatabaseAndCollection)
- Unit tests covering error cases
- **Performance benchmarks** (`benchmark_test.go`):
  - 23 benchmark tests covering critical functions
  - Memory allocation tracking
  - Input validation: ~24 ns/op with 0 allocations
  - PascalCase conversion: ~230 ns/op
  - Update detection: <3 ns/op
  - Pipeline detection: <1 ns/op

#### CI/CD
- GitHub Actions workflow for automated testing
- Multi-version Go testing (1.24, 1.25, 1.26)
- MongoDB service container for integration tests
- golangci-lint integration
- Code coverage reporting with Codecov
- Automated build verification
- Dedicated `govulncheck` job to catch reachable vulnerabilities in CI

#### Dependencies
- Updated `go.k6.io/k6` to v1.8.2
- Patched reachable CVEs in `grpc`, `golang.org/x/net`, `golang.org/x/text`, and `go.opentelemetry.io/otel` (+exporters)
- Pinned Go toolchain to 1.27.2

#### Documentation
- Removed duplicate content from README
- Added configuration section with timeout and connection pooling examples
- Added API reference section
- Added performance tips section
- Added error handling examples
- Added advanced find and bulk write examples
- Added CHANGELOG file
- **CONTRIBUTING.md**: Complete contribution guidelines with:
  - Code of conduct
  - Development setup instructions
  - Testing guidelines
  - PR process documentation
  - Coding standards
- **SECURITY.md**: Security best practices including:
  - Connection security (TLS/SSL)
  - Authentication mechanisms
  - Data protection guidelines
  - Testing considerations
  - Compliance considerations (GDPR, PCI DSS, HIPAA)
- **Complex aggregation example**: Multi-stage pipeline with $lookup, $group, $project

### Changed

#### Code Quality
- Extracted repeated database/collection access into `getCollection` helper
- Extracted context creation into `getContext` helper
- Centralized error message constants
- All operations now use context with timeout (no more `context.Background()`)
- Proper cursor closure with deferred `Close()` calls

#### Client Structure
- Client now stores `defaultTimeout` for configurable operation timeouts
- Better separation of concerns in client initialization
- **Retry support**: Added `retryWrites` and `retryReads` fields for transient failure handling

### Fixed

- Connection failures now properly disconnect and clean up resources
- Cursor leaks prevented with deferred Close() calls
- Invalid database names are now rejected before MongoDB operations
- Race conditions eliminated with proper context timeout handling

## Performance Improvements

- Connection pooling configuration exposed via client options
- Batch size control for large result sets
- Projection support to reduce data transfer
- Bulk operations for reduced network round trips

## Breaking Changes

None - all changes are backward compatible additions and improvements.

## Migration Guide

### For Existing Users

All existing code will continue to work. New features are opt-in:

**Before:**
```js
const results = client.find("db", "col", {}, null, 100);
```

**After (with new options):**
```js
const results = client.findWithOptions("db", "col", {}, {
    limit: 100,
    batch_size: 50,
    projection: { field1: 1, field2: 1 }
});
```

**Connection pooling:**
```js
// New: Configure connection pool
const options = {
    max_pool_size: 100,
    min_pool_size: 10
};
const client = xk6_mongo.newClientWithOptions(uri, options);
```

## Contributors

- Martin Ghazaryan - Initial implementation and improvements
