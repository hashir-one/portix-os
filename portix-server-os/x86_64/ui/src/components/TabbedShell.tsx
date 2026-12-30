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
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-1 border-b border-line pb-2">
        {tabs.map((t) => {
          const isAct = active === t.id;
          return (
            <button
              key={t.id}
              type="button"
              onClick={() => onChange(t.id)}
              className={`rounded-[4px] px-3 py-1.5 text-xs font-medium transition-colors ${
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
      <div key={active} className="anim-view">{children}</div>
    </div>
  );
}
