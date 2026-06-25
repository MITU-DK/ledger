import { useState } from 'react';
import { LedgerAPI, formatErrorMessage } from '../api';

interface TransferModalProps {
  accountId: string;
  sourceCurrency: string;
  onClose: () => void;
  onComplete: () => void;
}

export function TransferModal({ accountId, sourceCurrency, onClose, onComplete }: TransferModalProps) {
  const [to, setTo] = useState('');
  const [amount, setAmount] = useState('');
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
    if (!to.trim()) {
      setError('Destination Account ID is required.');
      return;
    }

    setLoading(true);
    try {
      await LedgerAPI.transfer(accountId, to, parsedAmount * 100, sourceCurrency);
      setTo('');
      setAmount('');
      onComplete();
    } catch (err: any) {
      setError(formatErrorMessage(err.response?.data?.message || err.message));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/20 backdrop-blur-[2px]" onClick={onClose} />
      <div className="relative z-10 w-full max-w-sm glass-card p-6 animate-slide-up shadow-lg">
        <h3 className="text-base font-bold text-textMain mb-1">Transfer Funds</h3>
        <p className="text-xs text-textMuted mb-5">
          From: <span className="font-mono font-semibold">{accountId}</span>
        </p>

        {error && (
          <div className="bg-danger/5 border border-danger/30 text-danger text-xs p-3 rounded-lg mb-4">
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label className="block text-xs font-medium text-textMuted mb-1.5">To Account ID</label>
            <input
              required
              type="text"
              value={to}
              onChange={e => setTo(e.target.value)}
              className="input-glass"
              placeholder="e.g., bob-account"
              autoFocus
            />
          </div>
          <div>
            <label className="block text-xs font-medium text-textMuted mb-1.5">Amount ({sourceCurrency})</label>
            <input
              required
              type="number"
              step="0.01"
              min="0.01"
              value={amount}
              onChange={e => setAmount(e.target.value)}
              className="input-glass font-semibold"
              placeholder="0.00"
            />
          </div>

          <div className="flex gap-3 pt-2">
            <button type="button" onClick={onClose} className="flex-1 btn-secondary text-sm py-2.5">
              Cancel
            </button>
            <button type="submit" disabled={loading} className="flex-1 btn-primary text-sm py-2.5">
              {loading ? 'Sending...' : 'Transfer'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
