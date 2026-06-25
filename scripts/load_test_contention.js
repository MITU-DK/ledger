/**
 * PHASE 2: OCC CONTENTION TEST (The Real Boss Fight)
 *
 * Strategy: All VUs transfer from the SAME source account to the SAME target
 * account simultaneously. This creates extreme lock contention, forcing our
 * Optimistic Concurrency Control (OCC) retry logic to fight for sequence numbers.
 *
 * What this proves:
 *  - No deadlocks: The system never hangs indefinitely.
 *  - No phantom money: Final source + target balance = exact starting amount.
 *  - OCC resilience: Transfers fail gracefully (409) or retry successfully.
 *
 * The teardown is the most important part — it's the proof.
 *
 * Stages:
 *   0-5s   : ramp up to 100 VUs (all targeting the SAME account)
 *   5-35s  : brutal sustained load
 *   35-40s : ramp down
 *
 * Run: k6 run scripts/load_test_contention.js
 */

import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter, Rate, Trend } from 'k6/metrics';

// ─── Config ──────────────────────────────────────────────────────────────────
const BASE_URL = 'http://localhost:8080/v1';
const SOURCE_ID = 'occ-source-account';
const TARGET_ID = 'occ-target-account';
const STARTING_FUNDS = 100_000_00;  // $100,000.00 in minor units
const TRANSFER_AMT = 1_00;   // $1.00 per transfer

// ─── Custom metrics ───────────────────────────────────────────────────────────
const txSuccess = new Counter('tx_success');
const txConflict = new Counter('tx_occ_conflict_409');  // expected — not bugs
const txError = new Counter('tx_hard_error');
const txDuration = new Trend('tx_duration_ms', true);
const errRate = new Rate('hard_error_rate');

// ─── k6 options ───────────────────────────────────────────────────────────────
export const options = {
  stages: [
    { duration: '5s', target: 100 },   // ramp to 100 concurrent VUs all on same account
    { duration: '30s', target: 100 },   // full contention
    { duration: '5s', target: 0 },   // ramp down
  ],
  thresholds: {
    http_req_duration: ['p(95)<2000'],   // most requests settle within 2s (includes OCC retries)
    hard_error_rate: ['rate<0.001'],   // near-zero hard failures (5xx)
    tx_success: ['count>50'],     // at least 50 successful transfers
  },
};

// ─── Setup ────────────────────────────────────────────────────────────────────
export function setup() {
  console.log('⚙️  Setting up OCC contention test...');

  const headers = { headers: { 'Content-Type': 'application/json' } };

  // Create source account
  http.post(`${BASE_URL}/accounts`, JSON.stringify({
    account_id: SOURCE_ID,
    account_type: 'ASSET',
    currency: 'USD',
    owner_name: 'OCC Source',
    allows_overdraft: false,
  }), headers);

  // Create target account
  http.post(`${BASE_URL}/accounts`, JSON.stringify({
    account_id: TARGET_ID,
    account_type: 'ASSET',
    currency: 'USD',
    owner_name: 'OCC Target',
    allows_overdraft: false,
  }), headers);

  // Fund source with $100,000
  const depRes = http.post(
    `${BASE_URL}/accounts/${SOURCE_ID}/deposits`,
    JSON.stringify({ amount_minor_units: STARTING_FUNDS, currency: 'USD' }),
    headers
  );

  const sourceBalance = JSON.parse(http.get(`${BASE_URL}/accounts/${SOURCE_ID}/balance`).body).balance_minor_units;
  const targetBalance = JSON.parse(http.get(`${BASE_URL}/accounts/${TARGET_ID}/balance`).body).balance_minor_units;

  console.log(`✅ Source balance: $${(sourceBalance / 100).toFixed(2)}`);
  console.log(`✅ Target balance: $${(targetBalance / 100).toFixed(2)}`);
  console.log(`🚀 Launching ${100} VUs all targeting the same account pair...`);

  return { sourceStartBalance: sourceBalance, targetStartBalance: targetBalance };
}

// ─── Default: all VUs hammer the same transfer simultaneously ─────────────────
export default function (data) {
  const start = Date.now();

  const res = http.post(
    `${BASE_URL}/transfers`,
    JSON.stringify({

      idempotency_key: `occ-${__VU}-${__ITER}-${Date.now()}`,
      from_account_id: SOURCE_ID,
      to_account_id: TARGET_ID,
      amount_minor_units: TRANSFER_AMT,
      currency: 'USD',
      description: 'OCC contention test transfer',
    }),
    { headers: { 'Content-Type': 'application/json' }, timeout: '10s' }
  );

  txDuration.add(Date.now() - start);

  if (res.status === 409) {
    // OCC conflict — our system correctly detected a sequence race. Not a bug.
    txConflict.add(1);
    errRate.add(0);
  } else if (res.status >= 200 && res.status < 300) {
    txSuccess.add(1);
    errRate.add(0);
    check(res, { 'transfer succeeded': () => true });
  } else {
    // 5xx or unexpected — this IS a real failure
    txError.add(1);
    errRate.add(1);
    console.error(`❌ Hard error: ${res.status} | ${res.body.substring(0, 200)}`);
  }

  // No sleep — pure sustained pressure
}

// ─── Teardown: The Proof — money must be perfectly conserved ─────────────────
export function teardown(data) {
  console.log('\n🔬 Running final money conservation audit...');

  const sourceRes = http.get(`${BASE_URL}/accounts/${SOURCE_ID}/balance`);
  const targetRes = http.get(`${BASE_URL}/accounts/${TARGET_ID}/balance`);

  if (sourceRes.status !== 200 || targetRes.status !== 200) {
    console.error('❌ Could not fetch final balances for integrity check!');
    return;
  }

  const sourceFinal = JSON.parse(sourceRes.body).balance_minor_units;
  const targetFinal = JSON.parse(targetRes.body).balance_minor_units;

  const totalStart = data.sourceStartBalance + data.targetStartBalance;
  const totalFinal = sourceFinal + targetFinal;
  const delta = totalFinal - totalStart;
  const conserved = delta === 0;

  const successCount = parseInt(JSON.parse(http.get(`${BASE_URL}/accounts/${TARGET_ID}/balance`).body).balance_minor_units / TRANSFER_AMT, 10);

  console.log(`\n${'═'.repeat(65)}`);
  console.log(`💰 OCC CONTENTION — MONEY CONSERVATION AUDIT`);
  console.log(`${'═'.repeat(65)}`);
  console.log(`Source START : $${(data.sourceStartBalance / 100).toFixed(2)}`);
  console.log(`Target START : $${(data.targetStartBalance / 100).toFixed(2)}`);
  console.log(`─────────────────────────────────────────────────────────────`);
  console.log(`Source FINAL : $${(sourceFinal / 100).toFixed(2)}`);
  console.log(`Target FINAL : $${(targetFinal / 100).toFixed(2)}`);
  console.log(`─────────────────────────────────────────────────────────────`);
  console.log(`Total START  : $${(totalStart / 100).toFixed(2)}`);
  console.log(`Total FINAL  : $${(totalFinal / 100).toFixed(2)}`);
  console.log(`Delta        : $${(delta / 100).toFixed(2)}`);
  console.log(`─────────────────────────────────────────────────────────────`);
  console.log(conserved
    ? `✅ PERFECT: Zero money created or destroyed under 100-VU contention.`
    : `❌ CORRUPTION: $${Math.abs(delta / 100).toFixed(2)} discrepancy detected!`
  );
  console.log(`${'═'.repeat(65)}\n`);
}
