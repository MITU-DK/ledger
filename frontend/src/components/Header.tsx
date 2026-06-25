import { Link } from 'react-router-dom';
import { ShieldCheck } from 'lucide-react';

export function Header() {
  return (
    <header className="flex justify-between items-center mb-10 animate-fade-in pb-6 border-b border-border">
      <Link to="/" className="flex items-center gap-3 hover:opacity-80 transition-opacity">
        <div className="p-2.5 bg-primary rounded-xl shadow-sm">
          <ShieldCheck size={22} className="text-white" />
        </div>
        <div>
          <h1 className="text-lg font-bold text-textMain tracking-tight">
            Nexus Ledger
          </h1>
          <p className="text-xs text-textMuted">Event-Sourced Core Banking</p>
        </div>
      </Link>
      <span className="text-xs font-medium text-textMuted bg-surfaceAlt border border-border px-3 py-1.5 rounded-full">
        v1.0 · Local Dev
      </span>
    </header>
  );
}
