import { useId } from 'react';

export function TabbedShell<T extends string>({
  tabs,
  active,
  onChange,
  children,
}: {
  tabs: { id: T; label: string }[];
  active: T;
  onChange: (id: T) => void;
  children: React.ReactNode;
}) {
  const baseId = useId();
  const handleKey = (e: React.KeyboardEvent, idx: number) => {
    if (e.key === 'ArrowRight') {
      e.preventDefault();
      onChange(tabs[(idx + 1) % tabs.length].id);
    } else if (e.key === 'ArrowLeft') {
      e.preventDefault();
      onChange(tabs[(idx - 1 + tabs.length) % tabs.length].id);
    }
  };
  return (
    <div className="space-y-4">
      <div role="tablist" className="flex flex-wrap items-center gap-1 border-b border-line pb-2">
        {tabs.map((t, idx) => {
          const isAct = active === t.id;
          return (
            <button
              key={t.id}
              id={`${baseId}-tab-${t.id}`}
              type="button"
              role="tab"
              aria-selected={isAct}
              aria-controls={`${baseId}-panel-${t.id}`}
              tabIndex={isAct ? 0 : -1}
              onClick={() => onChange(t.id)}
              onKeyDown={(e) => handleKey(e, idx)}
              className={`min-h-8 rounded-[4px] px-3 py-1.5 text-xs font-medium transition-colors ${
                isAct
                  ? 'bg-elevated text-ink ring-1 ring-line'
                  : 'text-muted hover:bg-elevated/50 hover:text-ink'
              }`}
            >
              {t.label}
            </button>
          );
        })}
      </div>
      <div
        id={`${baseId}-panel-${active}`}
        role="tabpanel"
        aria-labelledby={`${baseId}-tab-${active}`}
        key={active}
        className="anim-view"
      >
        {children}
      </div>
    </div>
  );
}
