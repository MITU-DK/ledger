import { useState } from 'react';
import { LedgerAPI, formatErrorMessage } from '../api';

interface TransactionModalProps {
  accountId: string;
  type: 'deposit' | 'withdraw';
  onClose: () => void;
  onComplete: () => void;
}

export function TransactionModal({ accountId, type, onClose, onComplete }: TransactionModalProps) {
  const [amount, setAmount] = useState('');
  const [currency, setCurrency] = useState('USD');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');

    const parsedAmount = parseFloat(amount);
    if (isNaN(parsedAmount) || parsedAmount <= 0) {
      setError('Amount must be a valid number greater than 0.');
      return;
    }

    setLoading(true);
    try {
      if (type === 'deposit') {
        await LedgerAPI.deposit(accountId, parsedAmount * 100, currency);
      } else {
        await LedgerAPI.withdraw(accountId, parsedAmount * 100, currency);
      }
      onComplete();
    } catch (err: any) {
      setError(formatErrorMessage(err.response?.data?.message || err.message));
    } finally {
      setLoading(false);
    }
  };

  const isDeposit = type === 'deposit';

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/20 backdrop-blur-[2px]" onClick={onClose} />
      <div className="relative z-10 w-full max-w-sm glass-card p-6 animate-slide-up shadow-lg">
        <h3 className="text-base font-bold text-textMain mb-1">
          {isDeposit ? 'Deposit Funds' : 'Withdraw Funds'}
        </h3>
        <p className="text-xs text-textMuted mb-5">
          Account: <span className="font-mono font-semibold">{accountId}</span>
        </p>

        {error && (
          <div className="bg-danger/5 border border-danger/30 text-danger text-xs p-3 rounded-lg mb-4">
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label className="block text-xs font-medium text-textMuted mb-1.5">Amount</label>
            <input
              type="number"
              step="0.01"
              min="0.01"
              required
              value={amount}
              onChange={(e) => setAmount(e.target.value)}
              className="input-glass text-lg font-semibold"
              placeholder="0.00"
              autoFocus
            />
          </div>

          <div>
            <label className="block text-xs font-medium text-textMuted mb-1.5">Currency</label>
            <select
              value={currency}
              onChange={(e) => setCurrency(e.target.value)}
              className="input-glass"
            >
              <option value="USD">USD</option>
              <option value="EUR">EUR</option>
              <option value="GBP">GBP</option>
              <option value="INR">INR</option>
              <option value="JPY">JPY</option>
            </select>
          </div>

          <div className="flex gap-3 pt-2">
            <button type="button" onClick={onClose} className="flex-1 btn-secondary text-sm py-2.5">
              Cancel
            </button>
            <button
              type="submit"
              disabled={loading}
              className={`flex-1 text-sm py-2.5 font-semibold rounded-xl transition-all disabled:opacity-40 disabled:cursor-not-allowed ${
                isDeposit
                  ? 'bg-accent text-white hover:bg-accent/90'
                  : 'bg-danger text-white hover:bg-danger/90'
              }`}
            >
              {loading ? 'Processing...' : isDeposit ? 'Deposit' : 'Withdraw'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
