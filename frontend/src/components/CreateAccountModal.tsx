import { useState } from 'react';
import { LedgerAPI, formatErrorMessage } from '../api';

interface CreateAccountModalProps {
  onClose: () => void;
  onComplete: (accountId: string) => void;
}

export function CreateAccountModal({ onClose, onComplete }: CreateAccountModalProps) {
  const [accountId, setAccountId] = useState('');
  const [currency, setCurrency] = useState('USD');
  const [accountType, setAccountType] = useState('ASSET');
  const [ownerName, setOwnerName] = useState('');
  const [allowsOverdraft, setAllowsOverdraft] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');

    const trimmedId = accountId.trim();
    if (!trimmedId) { setError('Account ID cannot be empty'); return; }
    if (trimmedId.includes(' ')) { setError('Account ID cannot contain spaces'); return; }
    if (trimmedId.length < 3) { setError('Account ID must be at least 3 characters'); return; }
    if (!ownerName.trim()) { setError('Owner name is required'); return; }

    setLoading(true);
    try {
      await LedgerAPI.openAccount(trimmedId, currency, accountType, ownerName.trim(), allowsOverdraft);
      onComplete(trimmedId);
    } catch (err: any) {
      setError(formatErrorMessage(err.response?.data?.message || err.message));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/20 backdrop-blur-[2px]" onClick={onClose} />
      <div className="relative z-10 w-full max-w-md glass-card p-6 animate-slide-up shadow-lg">
        <h3 className="text-base font-bold text-textMain mb-5">Open New Account</h3>

        {error && (
          <div className="bg-danger/5 border border-danger/30 text-danger text-xs p-3 rounded-lg mb-4">
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-xs font-medium text-textMuted mb-1.5">Account ID</label>
              <input
                required type="text" value={accountId}
                onChange={e => setAccountId(e.target.value)}
                className="input-glass text-sm" placeholder="e.g., alice-123" autoFocus
              />
            </div>
            <div>
              <label className="block text-xs font-medium text-textMuted mb-1.5">Currency</label>
              <select value={currency} onChange={e => setCurrency(e.target.value)} className="input-glass text-sm">
                <option value="USD">USD</option>
                <option value="EUR">EUR</option>
                <option value="GBP">GBP</option>
                <option value="JPY">JPY</option>
                <option value="INR">INR</option>
              </select>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-xs font-medium text-textMuted mb-1.5">Owner Name</label>
              <input
                required type="text" value={ownerName}
                onChange={e => setOwnerName(e.target.value)}
                className="input-glass text-sm" placeholder="e.g., Alice Corp"
              />
            </div>
            <div>
              <label className="block text-xs font-medium text-textMuted mb-1.5">Account Type</label>
              <select value={accountType} onChange={e => setAccountType(e.target.value)} className="input-glass text-sm">
                <option value="ASSET">ASSET</option>
                <option value="LIABILITY">LIABILITY</option>
                <option value="EQUITY">EQUITY</option>
                <option value="REVENUE">REVENUE</option>
                <option value="EXPENSE">EXPENSE</option>
              </select>
            </div>
          </div>

          <div className="flex items-center gap-3 p-3 bg-surfaceAlt rounded-xl border border-border">
            <input
              type="checkbox" id="overdraft" checked={allowsOverdraft}
              onChange={e => setAllowsOverdraft(e.target.checked)}
              className="w-4 h-4 accent-primary rounded"
            />
            <label htmlFor="overdraft" className="text-xs text-textMain cursor-pointer flex-1">
              Allow Overdraft <span className="text-textMuted">(balance can go below zero)</span>
            </label>
          </div>

          <div className="flex gap-3 pt-1">
            <button type="button" onClick={onClose} className="flex-1 btn-secondary text-sm py-2.5">Cancel</button>
            <button type="submit" disabled={loading} className="flex-1 btn-primary text-sm py-2.5">
              {loading ? 'Creating...' : 'Create Account'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
