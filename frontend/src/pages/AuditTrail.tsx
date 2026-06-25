import { useState, useEffect } from 'react';
import { useParams, Link } from 'react-router-dom';
import { LedgerAPI, formatErrorMessage, type AuditEvent } from '../api';
import { Activity, RefreshCw, ArrowLeft } from 'lucide-react';
import clsx from 'clsx';

export function AuditTrail() {
  const { accountId } = useParams<{ accountId: string }>();
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const fetchAudit = async () => {
    if (!accountId) return;
    setLoading(true);
    setError('');
    try {
      const res = await LedgerAPI.getAudit(accountId);
      setEvents(res.Events.reverse()); // Newest first
    } catch (err: any) {
      setError(formatErrorMessage(err.response?.data?.message || err.message));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchAudit();
  }, [accountId]);

  if (error) {
    return (
      <div className="space-y-6">
        <Link to="/" className="inline-flex items-center gap-2 text-gray-400 hover:text-white transition-colors">
          <ArrowLeft size={20} /> Back to Dashboard
        </Link>
        <div className="bg-danger/20 border border-danger/50 text-danger p-4 rounded-xl">
          {error}
        </div>
      </div>
    );
  }

  // Determine if an event is positive (money coming IN) from the user's perspective.
  // We use event_type, not entry_type, because double-entry bookkeeping labels
  // deposits as 'Debit' on an ASSET account — which looks wrong to a user.
  const isPositiveEvent = (eventType: string) => {
    const lower = eventType.toLowerCase();
    return lower.includes('deposit') || lower.includes('credit') || lower.includes('inflow');
  };

  return (
    <div className="space-y-6 max-w-4xl animate-fade-in">
      {/* Header */}
      <div className="flex justify-between items-center">
        <Link to="/" className="inline-flex items-center gap-2 text-textMuted hover:text-textMain transition-colors bg-surface px-4 py-2 rounded-xl border border-border hover:shadow-sm">
          <ArrowLeft size={18} /> Back
        </Link>
        <div className="text-right">
          <p className="text-xs text-textMuted uppercase tracking-widest font-semibold">Account</p>
          <h2 className="text-xl font-bold font-mono text-primary">{accountId}</h2>
        </div>
      </div>

      <div className="glass-card">
        {/* Card header */}
        <div className="px-6 py-4 border-b border-border flex justify-between items-center">
          <h3 className="font-semibold text-base flex items-center gap-2 text-textMain">
            <Activity className="text-primary" size={18} />
            Immutable Audit Trail
          </h3>
          <button onClick={fetchAudit} title="Refresh" className="p-2 hover:bg-surfaceAlt rounded-lg transition-colors border border-transparent hover:border-border">
            <RefreshCw size={16} className={clsx("text-textMuted", loading && "animate-spin text-primary")} />
          </button>
        </div>

        <div className="divide-y divide-border">
          {loading && events.length === 0 ? (
            <div className="text-center text-textMuted py-16 animate-pulse text-sm">Loading ledger history...</div>
          ) : events.length === 0 ? (
            <div className="text-center text-textMuted py-16 text-sm">No events found for this account.</div>
          ) : (
            events.map((evt, idx) => {
              const positive = isPositiveEvent(evt.event_type);
              return (
                <div key={evt.event_id} className="flex gap-4 px-6 py-5 hover:bg-surfaceAlt transition-colors animate-slide-up" style={{ animationDelay: `${Math.min(idx * 30, 300)}ms` }}>
                  {/* Left: sequence badge */}
                  <div className="flex-shrink-0 pt-0.5">
                    <span className="inline-block font-mono text-xs font-semibold text-primary bg-primary/10 border border-primary/20 px-2 py-1 rounded-md">
                      #{evt.sequence_number}
                    </span>
                  </div>

                  {/* Middle: event details */}
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2 mb-1">
                      <span className="font-semibold text-sm text-textMain">{evt.event_type}</span>
                      {evt.payload.Description && (
                        <span className="text-xs text-textMuted">— {evt.payload.Description}</span>
                      )}
                    </div>
                    <p className="text-xs text-textMuted">
                      {new Date(evt.occurred_at).toLocaleString(undefined, {
                        year: 'numeric', month: 'short', day: 'numeric',
                        hour: '2-digit', minute: '2-digit', second: '2-digit'
                      })}
                    </p>
                  </div>

                  {/* Right: amount — color based on event direction, NOT entry type */}
                  {evt.payload.Entries && evt.payload.Entries.length > 0 && (
                    <div className="flex-shrink-0 text-right">
                      {evt.payload.Entries.map((entry, i) => (
                        <span
                          key={i}
                          className={clsx(
                            'font-mono text-sm font-bold px-3 py-1 rounded-lg',
                            positive
                              ? 'text-accent bg-accent/10'
                              : 'text-danger bg-danger/10'
                          )}
                        >
                          {positive ? '+' : '-'}{(entry.Amount.Amount / 100).toFixed(2)} {entry.Amount.Currency}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      </div>
    </div>
  );
}
