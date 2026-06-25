package domain

import (
	"errors"
	"fmt"
	"testing"
)

//Money Tests

func TestMoney_Add(t *testing.T) {
	tests := []struct {
		name    string
		a       Money
		b       Money
		want    Money
		wantErr bool
	}{
		{
			name: "same currency adds correctly",
			a:    NewMoney(1000, USD), // $10.00
			b:    NewMoney(500, USD),  // $5.00
			want: NewMoney(1500, USD), // $15.00
		},
		{
			name:    "different currencies returns error",
			a:       NewMoney(1000, USD),
			b:       NewMoney(500, EUR),
			wantErr: true,
		},
		{
			name: "adding zero is identity",
			a:    NewMoney(999, INR),
			b:    NewMoney(0, INR),
			want: NewMoney(999, INR),
		},
		{
			name: "negative plus positive",
			a:    NewMoney(-500, USD),
			b:    NewMoney(200, USD),
			want: NewMoney(-300, USD),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.a.Add(tc.b)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !errors.Is(err, ErrCurrencyMismatch) {
					t.Errorf("expected ErrCurrencyMismatch, got: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("Add() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMoney_Subtract(t *testing.T) {
	tests := []struct {
		name    string
		a       Money
		b       Money
		want    Money
		wantErr bool
	}{
		{
			name: "standard subtraction",
			a:    NewMoney(1000, USD),
			b:    NewMoney(400, USD),
			want: NewMoney(600, USD),
		},
		{
			name: "subtraction resulting in negative (overdraft scenario)",
			a:    NewMoney(100, USD),
			b:    NewMoney(500, USD),
			want: NewMoney(-400, USD), // Result is negative — that's valid here
		},
		{
			name:    "different currencies returns error",
			a:       NewMoney(1000, USD),
			b:       NewMoney(1000, INR),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.a.Subtract(tc.b)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("Subtract() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMoney_IsZero_IsNegative_IsPositive(t *testing.T) {
	if !NewMoney(0, USD).IsZero() {
		t.Error("expected zero money to be zero")
	}
	if NewMoney(1, USD).IsZero() {
		t.Error("expected non-zero money to not be zero")
	}
	if !NewMoney(-1, USD).IsNegative() {
		t.Error("expected -1 to be negative")
	}
	if NewMoney(1, USD).IsNegative() {
		t.Error("expected 1 to not be negative")
	}
	if !NewMoney(1, USD).IsPositive() {
		t.Error("expected 1 to be positive")
	}
}

// ─── Transaction.Validate() Tests ────────────────────────────────────────────

func TestTransaction_Validate(t *testing.T) {
	tests := []struct {
		name    string
		tx      Transaction
		wantErr error
	}{
		{
			name: "valid same-currency balanced transaction",
			tx: Transaction{
				ID: "tx-001",
				Entries: []Entry{
					{AccountID: "account-A", EntryType: Debit, Amount: NewMoney(5000, USD)},
					{AccountID: "account-B", EntryType: Credit, Amount: NewMoney(5000, USD)},
				},
			},
			wantErr: nil,
		},
		{
			name: "valid multi-leg transaction (deposit from external source)",
			tx: Transaction{
				ID: "tx-002",
				Entries: []Entry{
					{AccountID: "cash", EntryType: Debit, Amount: NewMoney(10000, USD)},
					{AccountID: "customer-liab", EntryType: Credit, Amount: NewMoney(7000, USD)},
					{AccountID: "fees-revenue", EntryType: Credit, Amount: NewMoney(3000, USD)},
				},
			},
			wantErr: nil,
		},
		{
			name: "valid cross-currency FX Clearing transaction",
			tx: Transaction{
				ID: "tx-003",
				Entries: []Entry{
					// USD legs net to 0: 10000 debit == 10000 credit
					{AccountID: "user-a", EntryType: Debit, Amount: NewMoney(10000, USD)},
					{AccountID: "fx-clearing", EntryType: Credit, Amount: NewMoney(10000, USD)},
					// EUR legs net to 0: 9500 debit == 9500 credit
					{AccountID: "fx-clearing", EntryType: Debit, Amount: NewMoney(9500, EUR)},
					{AccountID: "user-b", EntryType: Credit, Amount: NewMoney(9500, EUR)},
				},
			},
			wantErr: nil,
		},
		{
			name: "only one entry — violates double-entry",
			tx: Transaction{
				ID: "tx-004",
				Entries: []Entry{
					{AccountID: "account-A", EntryType: Debit, Amount: NewMoney(5000, USD)},
				},
			},
			wantErr: ErrSingleEntry,
		},
		{
			name: "zero entries",
			tx: Transaction{
				ID:      "tx-005",
				Entries: []Entry{},
			},
			wantErr: ErrSingleEntry,
		},
		{
			name: "imbalanced transaction — debits != credits",
			tx: Transaction{
				ID: "tx-006",
				Entries: []Entry{
					{AccountID: "account-A", EntryType: Debit, Amount: NewMoney(5000, USD)},
					{AccountID: "account-B", EntryType: Credit, Amount: NewMoney(3000, USD)}, // $20 missing!
				},
			},
			wantErr: ErrImbalancedTransaction,
		},
		{
			name: "entry with zero amount — disallowed",
			tx: Transaction{
				ID: "tx-007",
				Entries: []Entry{
					{AccountID: "account-A", EntryType: Debit, Amount: NewMoney(0, USD)},
					{AccountID: "account-B", EntryType: Credit, Amount: NewMoney(0, USD)},
				},
			},
			wantErr: ErrNonPositiveEntryAmount,
		},
		{
			name: "entry with negative amount — disallowed (use EntryType for direction)",
			tx: Transaction{
				ID: "tx-008",
				Entries: []Entry{
					{AccountID: "account-A", EntryType: Debit, Amount: NewMoney(-100, USD)},
					{AccountID: "account-B", EntryType: Credit, Amount: NewMoney(-100, USD)},
				},
			},
			wantErr: ErrNonPositiveEntryAmount,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.tx.Validate()
			if tc.wantErr == nil {
				if err != nil {
					t.Errorf("Validate() returned unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() expected error %v, got nil", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("Validate() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

// TestNewTransfer is a quick smoke test for the convenience constructor.
func TestNewTransfer(t *testing.T) {
	tx := NewTransfer("tx-001", "account-A", "account-B", NewMoney(10000, USD), "test transfer")
	if err := tx.Validate(); err != nil {
		t.Errorf("NewTransfer produced invalid transaction: %v", err)
	}
	if len(tx.Entries) != 2 {
		t.Errorf("expected 2 entries, got %d", len(tx.Entries))
	}
	_ = fmt.Sprintf("transaction created: %s", tx.ID) // use fmt to avoid import error
}
