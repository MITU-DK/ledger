/**
 * PHASE 1: RAW THROUGHPUT TEST
 *
 * Strategy: Spread load across 500 independent accounts so each account
 * is rarely hit twice concurrently. This minimises OCC retries and maximises
 * raw request-per-second throughput.
 *
 * Stages:
 *   0-10s  : ramp up to 50 VUs
 *   10-40s : sustain 50 VUs hammering random transfers
 *   40-50s : ramp down
 *
 * After the run, teardown verifies that total money is conserved —
 * proving zero data loss or duplication under concurrent load.
 *
 * Run: k6 run scripts/load_test_throughput.js
 */

import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter, Rate, Trend } from 'k6/metrics';

// ─── Config ──────────────────────────────────────────────────────────────────
const BASE_URL = 'http://localhost:8080/v1';
const NUM_ACCOUNTS = 500;          // pool of accounts spread across VUs
const INITIAL_DEPOSIT = 1_000_00;  // $1,000.00 per account (minor units)
const TRANSFER_AMOUNT = 1_00;      // $1.00 per transfer between accounts

// ─── Custom metrics ───────────────────────────────────────────────────────────
const transferErrors = new Counter('transfer_errors');
const transferSuccess = new Counter('transfer_success');
const occ_retries = new Counter('occ_retries_409');
const transferDuration = new Trend('transfer_duration_ms', true);
const errorRate = new Rate('error_rate');

// ─── k6 options ───────────────────────────────────────────────────────────────
export const options = {
  stages: [
    { duration: '10s', target: 50 },   // ramp up
    { duration: '30s', target: 50 },   // sustained high load
    { duration: '10s', target: 0 },   // ramp down
  ],
  thresholds: {
    http_req_duration: ['p(95)<500'],   // 95% of requests < 500ms
    error_rate: ['rate<0.02'],   // less than 2% hard failures
    transfer_success: ['count>100'],   // at least 100 successful transfers
  },
};

// ─── Helpers ─────────────────────────────────────────────────────────────────
function accountId(i) {
  return `throughput-acct-${String(i).padStart(4, '0')}`;
}

function randomInt(min, max) {
  return Math.floor(Math.random() * (max - min + 1)) + min; //this is used to pick two different accounts at random
}

// ─── Setup: create accounts & fund them (runs ONCE before VUs start) ─────────
export function setup() {
  console.log(`⚙️  Creating ${NUM_ACCOUNTS} accounts and funding them...`);

  const created = [];

  for (let i = 0; i < NUM_ACCOUNTS; i++) {
    const id = accountId(i);

    // Create account
    const openRes = http.post(
      `${BASE_URL}/accounts`,
      JSON.stringify({
        account_id: id,
        account_type: 'ASSET',
        currency: 'USD',
        owner_name: `Throughput Test Account ${i}`,
        allows_overdraft: false,
      }),
      { headers: { 'Content-Type': 'application/json' } }
    );

    if (openRes.status !== 201 && openRes.status !== 200 && openRes.status !== 409) {
      console.error(`❌ Failed to create account ${id}: ${openRes.status} ${openRes.body}`);
      continue;
    }

    // Fund account (ignore if already has funds from a previous run)
    const depRes = http.post(
      `${BASE_URL}/accounts/${id}/deposits`,
      JSON.stringify({ amount_minor_units: INITIAL_DEPOSIT, currency: 'USD' }),
      { headers: { 'Content-Type': 'application/json' } }
    );

    if (depRes.status === 200 || depRes.status === 201) {
      created.push(id);
    }
  }

  console.log(`✅ Setup complete. ${created.length} accounts funded.`);
  return { accounts: created };
}

// ─── Default function: each VU calls this in a tight loop ─────────────────────
export default function (data) {
  const accounts = data.accounts;
  if (!accounts || accounts.length < 2) return;

  // Pick two different accounts at random
  let fromIdx = randomInt(0, accounts.length - 1);
  let toIdx = randomInt(0, accounts.length - 1);
  while (toIdx === fromIdx) {
    toIdx = randomInt(0, accounts.length - 1);
  }

  const from = accounts[fromIdx];
  const to = accounts[toIdx];
  const start = Date.now();

  const res = http.post(
    `${BASE_URL}/transfers`,
    JSON.stringify({
      idempotency_key: `throughput-${__VU}-${__ITER}-${Date.now()}`,
      from_account_id: from,
      to_account_id: to,
      amount_minor_units: TRANSFER_AMOUNT,
      currency: 'USD',
      description: 'Load test transfer',
    }),
    { headers: { 'Content-Type': 'application/json' }, timeout: '5s' }
  );

  const duration = Date.now() - start;
  transferDuration.add(duration);

  const ok = check(res, { 'transfer 2xx': (r) => r.status >= 200 && r.status < 300, });

  if (res.status === 409) {
    // OCC conflict – counted separately, not a real error
    occ_retries.add(1);
    errorRate.add(0);
  } else if (!ok) {
    transferErrors.add(1);
    errorRate.add(1);
    if (__ITER % 50 === 0) {
      console.error(`Transfer failed: ${res.status} | from=${from} to=${to} | body=${res.body.substring(0, 200)}`);
    }
  } else {
    transferSuccess.add(1);
    errorRate.add(0);
  }

  sleep(0.01); // 10ms think time — keeps connections healthy without throttling
}

// ─── Teardown: verify zero money was created or destroyed ─────────────────────
export function teardown(data) {
  const accounts = data.accounts;
  if (!accounts || accounts.length === 0) return;

  console.log('\n🔍 Verifying data integrity — checking total money is conserved...');

  let totalBalance = 0;
  let failures = 0;

  for (const id of accounts) {
    const res = http.get(`${BASE_URL}/accounts/${id}/balance`);
    if (res.status === 200) {
      const body = JSON.parse(res.body);
      totalBalance += body.balance_minor_units;
    } else {
      failures++;
    }
  }

  const expectedTotal = accounts.length * INITIAL_DEPOSIT;
  const conserved = totalBalance === expectedTotal;

  console.log(`\n${'='.repeat(60)}`);
  console.log(`💰 MONEY CONSERVATION REPORT`);
  console.log(`${'='.repeat(60)}`);
  console.log(`Expected total : $${(expectedTotal / 100).toFixed(2)}`);
  console.log(`Actual total   : $${(totalBalance / 100).toFixed(2)}`);
  console.log(`Delta          : $${((totalBalance - expectedTotal) / 100).toFixed(2)}`);
  console.log(`Balance errors : ${failures}`);
  console.log(conserved
    ? `✅ PERFECT: Zero money created or destroyed. Data integrity is guaranteed.`
    : `❌ CORRUPTION DETECTED: $${Math.abs((totalBalance - expectedTotal) / 100).toFixed(2)} discrepancy!`
  );
  console.log(`${'='.repeat(60)}\n`);
}
