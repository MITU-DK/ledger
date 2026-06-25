import axios from 'axios';

// In Docker: VITE_API_URL is injected at build time via --build-arg in docker-compose.
// In local dev: falls back to localhost:8080 so nothing breaks.
const API_URL = import.meta.env.VITE_API_URL ?? 'http://localhost:8080/v1';

export const api = axios.create({
  baseURL: API_URL,
  headers: {
    'Content-Type': 'application/json',
  },
});

export interface Amount {
  Amount: number;
  Currency: string;
}

export interface AccountState {
  AccountID: string;
  Balance: Amount;
  Status: string;
  LastSequenceNumber: number;
}

export interface Event {
  ID: string;
  AccID: string;
  Timestamp: string;
  SeqNum: number;
  TransactionID?: string;
  Currency?: string;
  OverdraftLimit?: number;
  Reason?: string;
  Description?: string;
  Entries?: Array<{
    AccountID: string;
    EntryType: 'Debit' | 'Credit';
    Amount: Amount;
  }>;
}

// Ensure the backend sends proper payload JSON. Since we just have standard json, we'll map what we have.
// In the Go code, the audit trail returns raw Database Rows. The payload is the JSON representation.
export interface AuditEvent {
  event_id: string;
  account_id: string;
  event_type: string;
  sequence_number: number;
  occurred_at: string;
  payload: Event;
}

export const LedgerAPI = {
  openAccount: async (
    accountId: string, 
    currency: string, 
    accountType: string, 
    ownerName: string, 
    allowsOverdraft: boolean
  ) => {
    return api.post('/accounts', {
      account_id: accountId,
      account_type: accountType,
      currency: currency,
      owner_name: ownerName,
      allows_overdraft: allowsOverdraft
    });
  },

  getBalance: async (accountId: string) => {
    const res = await api.get(`/accounts/${accountId}/balance`);
    // Note: The frontend uses AccountState shape for state, but backend returns BalanceResponse.
    // Let's map it so Home.tsx doesn't break.
    const data = res.data;
    return {
      State: {
        AccountID: data.account_id,
        Balance: { Amount: data.balance_minor_units, Currency: data.currency },
        Status: data.is_open ? 'OPEN' : 'CLOSED',
        LastSequenceNumber: data.last_sequence_number
      }
    };
  },

  getAudit: async (accountId: string) => {
    const res = await api.get(`/accounts/${accountId}/audit`);
    // Map AuditResponse to what AuditTrail expects.
    const data = res.data;
    const mappedEvents = data.entries.map((entry: any) => ({
      event_id: entry.sequence_number.toString(),
      account_id: data.account_id,
      event_type: entry.event_type,
      sequence_number: entry.sequence_number,
      occurred_at: entry.occurred_at,
      payload: {
        Description: entry.description,
        Entries: [
          { AccountID: data.account_id, EntryType: entry.entry_type, Amount: { Amount: entry.amount_minor_units, Currency: entry.currency } }
        ]
      }
    }));
    return { Events: mappedEvents };
  },

  deposit: async (accountId: string, amountMinorUnits: number, currency: string) => {
    return api.post(`/accounts/${accountId}/deposits`, {
      amount_minor_units: amountMinorUnits,
      currency: currency,
    });
  },

  withdraw: async (accountId: string, amountMinorUnits: number, currency: string) => {
    return api.post(`/accounts/${accountId}/withdrawals`, {
      amount_minor_units: amountMinorUnits,
      currency: currency,
    });
  },

  transfer: async (from: string, to: string, amountMinorUnits: number, sourceCurrency: string) => {
    return api.post('/transfers', {
      idempotency_key: crypto.randomUUID(),
      from_account_id: from,
      to_account_id: to,
      amount_minor_units: amountMinorUnits,
      currency: sourceCurrency, 
      description: `Transfer to ${to}`,
    });
  },
};

export const formatErrorMessage = (msg: string): string => {
  if (!msg) return 'An unknown error occurred';
  // The backend returns amounts in minor units (e.g. 4000) inside error strings.
  // We look for numbers that appear near words like 'balance', 'amount', or currency codes.
  // Specifically, if the backend uses format like "{4000 USD}" or "4000 USD" or "amount=4000"
  return msg.replace(/(-?\d+)(?=\s*(USD|EUR|GBP|JPY|INR|\}))/gi, (match, digits) => {
    const val = parseInt(digits, 10);
    if (!isNaN(val)) {
      return (val / 100).toFixed(2);
    }
    return match;
  });
};
