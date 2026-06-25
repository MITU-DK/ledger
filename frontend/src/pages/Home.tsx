import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { LedgerAPI, formatErrorMessage, type AccountState } from '../api';
import { Wallet, ArrowRightLeft, ArrowDownToLine, ArrowUpFromLine, Search, ShieldCheck, Activity, Plus } from 'lucide-react';
import { TransferModal } from '../components/TransferModal';
import { CreateAccountModal } from '../components/CreateAccountModal';
import { TransactionModal } from '../components/TransactionModal';

export function Home() {
  const [searchId, setSearchId] = useState('');
  const [state, setState] = useState<AccountState | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [showTransfer, setShowTransfer] = useState(false);
  const [showCreate, setShowCreate] = useState(false);
  const [transactionType, setTransactionType] = useState<'deposit' | 'withdraw' | null>(null);
  const navigate = useNavigate();

  const fetchAccount = async (id: string) => {
    if (!id.trim()) {
      setError('Please enter an Account ID');
      return;
    }
    setLoading(true);
    setError('');
    try {
      const balanceRes = await LedgerAPI.getBalance(id);
      setState(balanceRes.State);
    } catch (err: any) {
      setError(formatErrorMessage(err.response?.data?.message || err.message));
      setState(null);
    } finally {
      setLoading(false);
    }
  };

  const handleTransactionComplete = () => {
    setTransactionType(null);
    if (state) fetchAccount(state.AccountID);
  };

  return (
    <div className="space-y-8 animate-fade-in max-w-2xl mx-auto">

      {/* Search / Create bar */}
      <div className="glass-card p-5 flex flex-col sm:flex-row gap-3">
        <form
          onSubmit={(e) => { e.preventDefault(); fetchAccount(searchId); }}
          className="flex gap-2 flex-1"
        >
          <div className="relative flex-1">
            <Search size={16} className="absolute left-3 top-1/2 -translate-y-1/2 text-textMuted" />
            <input
              type="text"
              placeholder="Search by Account ID..."
              value={searchId}
              onChange={e => setSearchId(e.target.value)}
              className="input-glass pl-9 text-sm"
            />
          </div>
          <button type="submit" className="btn-secondary px-5 text-sm">
            {loading ? '...' : 'Load'}
          </button>
        </form>

        <div className="hidden sm:flex items-center text-textMuted text-xs font-medium">or</div>

        <button
          type="button"
          onClick={() => setShowCreate(true)}
          className="btn-primary flex items-center justify-center gap-2 px-5 text-sm"
        >
          <Plus size={16} /> New Account
        </button>
      </div>

      {/* Error */}
      {error && (
        <div className="bg-danger/5 border border-danger/30 text-danger text-sm p-4 rounded-xl animate-slide-up">
          {error}
        </div>
      )}

      {/* Account card */}
      {state ? (
        <div className="glass-card animate-slide-up">
          {/* Balance header */}
          <div className="p-6 border-b border-border flex justify-between items-center">
            <div>
              <p className="text-xs text-textMuted uppercase tracking-widest font-semibold mb-1">Available Balance</p>
              <div className="flex items-baseline gap-2">
                <span className="text-4xl font-bold text-textMain tracking-tight">
                  {(state.Balance.Amount / 100).toFixed(2)}
                </span>
                <span className="text-lg text-textMuted font-medium">{state.Balance.Currency}</span>
              </div>
            </div>
            <div className="p-3 bg-primary/10 rounded-xl">
              <Wallet className="text-primary" size={28} />
            </div>
          </div>

          {/* Account metadata */}
          <div className="px-6 py-4 border-b border-border space-y-3">
            <div className="flex justify-between text-sm items-center">
              <span className="text-textMuted">Account ID</span>
              <span className="font-mono font-semibold text-textMain">{state.AccountID}</span>
            </div>
            <div className="flex justify-between text-sm items-center">
              <span className="text-textMuted">Status</span>
              <span className="text-accent bg-accent/10 border border-accent/20 px-3 py-0.5 rounded-full text-xs font-bold tracking-wide">
                {state.Status}
              </span>
            </div>
            <div className="flex justify-between text-sm items-center">
              <span className="text-textMuted">Ledger Sequence</span>
              <span className="font-mono text-textMuted text-sm">#{state.LastSequenceNumber}</span>
            </div>
          </div>

          {/* Actions */}
          <div className="p-5 grid grid-cols-2 gap-3">
            <button
              onClick={() => setTransactionType('deposit')}
              className="btn-secondary flex items-center justify-center gap-2 py-3 text-sm text-accent border-accent/20 hover:bg-accent/5"
            >
              <ArrowDownToLine size={16} /> Deposit
            </button>
            <button
              onClick={() => setTransactionType('withdraw')}
              className="btn-secondary flex items-center justify-center gap-2 py-3 text-sm text-danger border-danger/20 hover:bg-danger/5"
            >
              <ArrowUpFromLine size={16} /> Withdraw
            </button>
            <button
              onClick={() => setShowTransfer(true)}
              className="col-span-2 btn-primary flex items-center justify-center gap-2 py-3 text-sm"
            >
              <ArrowRightLeft size={16} /> Transfer to Another Account
            </button>
            <button
              onClick={() => navigate(`/audit/${state.AccountID}`)}
              className="col-span-2 btn-secondary flex items-center justify-center gap-2 py-3 text-sm text-textMuted hover:text-primary"
            >
              <Activity size={16} /> View Full Audit Trail
            </button>
          </div>
        </div>
      ) : (
        !loading && !error && (
          <div className="glass-card h-64 flex flex-col items-center justify-center text-textMuted">
            <ShieldCheck size={40} className="mb-3 opacity-30 text-primary" />
            <p className="text-sm">Search for an account or create a new one to begin.</p>
          </div>
        )
      )}

      {/* Modals */}
      {showTransfer && state && (
        <TransferModal
          accountId={state.AccountID}
          sourceCurrency={state.Balance.Currency}
          onClose={() => setShowTransfer(false)}
          onComplete={() => { setShowTransfer(false); fetchAccount(state.AccountID); }}
        />
      )}

      {showCreate && (
        <CreateAccountModal
          onClose={() => setShowCreate(false)}
          onComplete={(newId) => {
            setShowCreate(false);
            setSearchId(newId);
            fetchAccount(newId);
          }}
        />
      )}

      {transactionType && state && (
        <TransactionModal
          accountId={state.AccountID}
          type={transactionType}
          onClose={() => setTransactionType(null)}
          onComplete={handleTransactionComplete}
        />
      )}
    </div>
  );
}
