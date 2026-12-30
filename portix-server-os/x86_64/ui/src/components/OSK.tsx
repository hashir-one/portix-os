import { useEffect, useState } from 'react';
import { Delete, ArrowLeft, ArrowRight, CornerDownLeft, Eye, EyeOff, X } from 'lucide-react';
import type { OSKLayout } from '../types';

interface OSKProps {
  visible: boolean;
  layout: OSKLayout;
  label?: string;
  isPassword?: boolean;
  isNumericInput?: boolean;
  onLayoutChange: (l: OSKLayout) => void;
  onKey: (key: string) => void;
  onClose: () => void;
  onTogglePW?: () => void;
  showPW?: boolean;
}

const QWERTY_ROWS = [
  ['1', '2', '3', '4', '5', '6', '7', '8', '9', '0'],
  ['q', 'w', 'e', 'r', 't', 'y', 'u', 'i', 'o', 'p'],
  ['a', 's', 'd', 'f', 'g', 'h', 'j', 'k', 'l'],
  ['z', 'x', 'c', 'v', 'b', 'n', 'm', '.', '-'],
];

const SYM_ROWS = [
  ['!', '@', '#', '$', '%', '^', '&', '*', '(', ')'],
  ['_', '+', '=', '[', ']', '{', '}', '|', ';', ':'],
  ["'", '"', ',', '<', '>', '?', '/', '\\', '~', '`'],
];

const NUM_ROWS = [
  ['7', '8', '9'],
  ['4', '5', '6'],
  ['1', '2', '3'],
  ['.', '0', ','],
];

export function OSK({ visible, layout, label, isPassword, isNumericInput, onLayoutChange, onKey, onClose, onTogglePW, showPW }: OSKProps) {
  const [shift, setShift] = useState(false);
  const [caps, setCaps] = useState(false);

  useEffect(() => {
    if (!visible) {
      setShift(false);
      setCaps(false);
    }
  }, [visible]);

  useEffect(() => {
    setShift(false);
  }, [label, layout]);

  if (!visible) return null;

  const upper = shift || caps;
  const tap = (k: string) => {
    onKey(k);
    if (shift && !caps && k.length === 1) setShift(false);
  };

  const keyCls =
    'h-8 min-w-0 flex-1 rounded-[4px] border border-line bg-elevated text-ink text-xs font-mono font-medium flex items-center justify-center select-none hover:border-cobalt active:bg-[#2563EB] active:text-white';

  return (
    <div
      className="osk-panel fixed bottom-0 left-0 right-0 z-50 border-t border-line bg-rail px-1.5 py-2 shadow-xl sm:px-4"
      role="region"
      aria-label="On-Screen Keyboard"
      onMouseDown={(e) => e.preventDefault()}
    >
      <div className="mx-auto max-w-[920px]">
        <div className="mb-1.5 flex items-center justify-between gap-2 text-xs">
          <div className="flex min-w-0 items-center gap-1.5">
            <span className="max-w-[110px] truncate font-mono uppercase text-dim sm:max-w-[200px]">{label || 'Keyboard'}</span>
            {(['qwerty', 'sym', 'num'] as OSKLayout[]).map((m) => (
              <button
                key={m}
                type="button"
                onClick={() => onLayoutChange(m)}
                className={`rounded-[4px] border px-2 py-0.5 font-mono text-[11px] uppercase ${
                  layout === m ? 'border-[#2563EB] bg-[#2563EB] text-white' : 'border-line text-muted hover:text-ink'
                }`}
              >
                {m === 'qwerty' ? 'ABC' : m === 'sym' ? 'SYM' : '123'}
              </button>
            ))}
            {isPassword && onTogglePW && (
              <button
                type="button"
                onClick={onTogglePW}
                className="btn-ghost flex items-center gap-1 px-2 py-0.5 text-[11px]"
                aria-label="Toggle password visibility"
              >
                {showPW ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                <span className="hidden sm:inline">{showPW ? 'Hide' : 'Show'}</span>
              </button>
            )}
          </div>
          <button type="button" onClick={onClose} className="btn-ghost flex shrink-0 items-center gap-1 px-2 py-0.5 text-[11px]" aria-label="Hide keyboard">
            <X className="size-3.5" /> Hide
          </button>
        </div>

        {layout === 'num' ? (
          <div className="mx-auto max-w-[340px] space-y-1 sm:space-y-1.5">
            {NUM_ROWS.map((row, ri) => (
              <div key={ri} className="flex gap-1 sm:gap-1.5">
                {row.map((ch) => {
                  const hideComma = isNumericInput && ch === ',';
                  return (
                    <button
                      key={ch}
                      type="button"
                      disabled={hideComma}
                      className={`${keyCls} disabled:opacity-30`}
                      onClick={() => tap(ch)}
                    >
                      {ch}
                    </button>
                  );
                })}
              </div>
            ))}
            <div className="flex gap-1 sm:gap-1.5">
              {!isNumericInput && (
                <>
                  <button type="button" className={keyCls} onClick={() => tap('-')}>-</button>
                  <button type="button" className={keyCls} onClick={() => tap('/')}>/</button>
                </>
              )}
              <button type="button" className={keyCls} onClick={() => tap('Backspace')} aria-label="Backspace">
                <Delete className="size-4" />
              </button>
              <button type="button" className="btn-cobalt flex h-8 flex-[1.5] items-center justify-center gap-1 text-xs" onClick={onClose}>
                <CornerDownLeft className="size-3.5" /> Done
              </button>
            </div>
          </div>
        ) : (
          <div className="space-y-1 sm:space-y-1.5">
            {(layout === 'sym' ? SYM_ROWS : QWERTY_ROWS).map((row, ri) => (
              <div key={ri} className="flex gap-1 sm:gap-1.5">
                {layout === 'qwerty' && ri === 3 && (
                  <button
                    type="button"
                    onClick={() => (shift && !caps ? (setCaps(true), setShift(false)) : caps ? setCaps(false) : setShift(true))}
                    className={`h-8 w-11 shrink-0 rounded-[4px] border font-mono text-[10px] sm:w-14 sm:text-[11px] ${
                      caps || shift ? 'border-[#2563EB] bg-[#2563EB] text-white' : 'border-line bg-elevated text-muted'
                    }`}
                  >
                    {caps ? 'CAPS' : 'Shift'}
                  </button>
                )}
                {row.map((ch) => {
                  const out = layout === 'qwerty' && upper && /^[a-z]$/.test(ch) ? ch.toUpperCase() : ch;
                  return (
                    <button key={ch} type="button" className={keyCls} onClick={() => tap(out)}>
                      {out}
                    </button>
                  );
                })}
              </div>
            ))}
            <div className="flex gap-1 sm:gap-1.5">
              <button type="button" className={`${keyCls} !max-w-[54px] text-[11px] sm:!max-w-[80px]`} onClick={() => onLayoutChange(layout === 'sym' ? 'qwerty' : 'sym')}>
                {layout === 'sym' ? 'ABC' : '!@#'}
              </button>
              <button type="button" className={`${keyCls} !flex-[4] text-xs text-muted`} onClick={() => tap(' ')}>
                Space
              </button>
              <button type="button" className={`${keyCls} !max-w-[38px] sm:!max-w-[52px]`} onClick={() => tap('_')}>
                _
              </button>
              <button type="button" className={`${keyCls} !max-w-[38px] sm:!max-w-[52px]`} onClick={() => tap('/')}>
                /
              </button>
              <button type="button" className={`${keyCls} !max-w-[34px] sm:!max-w-[44px]`} onClick={() => tap('ArrowLeft')} aria-label="Cursor left">
                <ArrowLeft className="size-3.5" />
              </button>
              <button type="button" className={`${keyCls} !max-w-[34px] sm:!max-w-[44px]`} onClick={() => tap('ArrowRight')} aria-label="Cursor right">
                <ArrowRight className="size-3.5" />
              </button>
              <button type="button" className={`${keyCls} !max-w-[44px] sm:!max-w-[60px]`} onClick={() => tap('Backspace')} aria-label="Backspace">
                <Delete className="size-4" />
              </button>
              <button type="button" className="btn-cobalt flex h-8 w-16 shrink-0 items-center justify-center gap-1 text-[11px] sm:w-24 sm:text-xs" onClick={onClose}>
                <CornerDownLeft className="size-3.5" /> Done
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
