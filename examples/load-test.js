// A ready-to-run load test. setup() seeds an "orders" collection, then every
// virtual user (VU) looks up random orders by ObjectId ({ $oid: ... }) and
// reads a page of pending orders sorted on two fields. teardown() drops the
// collection.
//
//   ./k6 run examples/load-test.js
//   ./k6 run -e MONGO_URI=mongodb://user:pass@host:27017 -e VUS=50 -e DURATION=2m examples/load-test.js
import { check } from 'k6';
import xk6_mongo from 'k6/x/mongo';

const MONGO_URI = __ENV.MONGO_URI || 'mongodb://localhost:27017';
const DB = 'xk6_mongo_loadtest';
const COLLECTION = 'orders';
const SEED_ORDERS = 500;
const PAGE_SIZE = 20;

export const options = {
  vus: Number(__ENV.VUS || 10),
  duration: __ENV.DURATION || '30s',
  thresholds: {
    checks: ['rate>0.99'],
    iteration_duration: ['p(95)<500'],
  },
};

// Each VU opens its own client when it starts.
const client = xk6_mongo.newClient(MONGO_URI);

// A fixed 24-character hex ObjectId for order number n.
function orderId(n) {
  return n.toString(16).padStart(24, '0');
}

export function setup() {
  client.dropCollection(DB, COLLECTION);

  const orders = [];
  for (let i = 1; i <= SEED_ORDERS; i++) {
    orders.push({
      _id: { $oid: orderId(i) }, // stored as a real ObjectId
      customer: `customer-${i % 25}`,
      status: i % 3 === 0 ? 'shipped' : 'pending',
      priority: (i % 3) + 1,
      total: (i * 37) % 1000,
      createdAt: { $date: new Date(Date.UTC(2026, 0, 1) + i * 3600000).toISOString() },
    });
  }
  client.insertMany(DB, COLLECTION, orders);

  // The compound index matches the sort below, in the same key order.
  client.createIndex(DB, COLLECTION, { status: 1, priority: -1, total: 1 });

  return { ids: orders.map((o) => o._id.$oid) };
}

export default function (data) {
  // 1. Point lookup by ObjectId.
  const id = data.ids[Math.floor(Math.random() * data.ids.length)];
  const order = client.findOne(DB, COLLECTION, { _id: { $oid: id } });
  check(order, {
    'order found by $oid': (o) => o !== null && o !== undefined && typeof o.customer === 'string',
  });

  // 2. A page of pending orders: highest priority first, then lowest total.
  const page = client.find(DB, COLLECTION, { status: 'pending' }, { priority: -1, total: 1 }, PAGE_SIZE);
  check(page, {
    'page is full': (p) => p.length === PAGE_SIZE,
    'sorted by priority desc, then total asc': (p) =>
      p.every((o, i) => i === 0 || p[i - 1].priority > o.priority ||
        (p[i - 1].priority === o.priority && p[i - 1].total <= o.total)),
  });
}

export function teardown() {
  client.dropCollection(DB, COLLECTION);
  client.disconnect();
}
