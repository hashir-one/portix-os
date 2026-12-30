import { useId } from 'react';

type PortixLogoProps = {
  size?: number;
  ready?: boolean;
  className?: string;
};

/**
 * Exact vector mark ported from portix-mobile-os bootanim.go:
 * pointed-top hexagon stroked #2E7CFF -> #22D3EE with white (or emerald) `>_` core,
 * set on #05070D so it stays razor-sharp on both Dark and Light themes.
 */
export function PortixLogo({ size = 28, ready = false, className = '' }: PortixLogoProps) {
  const gradId = `portix-hex-${useId().replace(/:/g, '')}`;
  const coreCol = ready ? '#34D399' : '#FFFFFF';

  return (
    <span
      className={`inline-flex shrink-0 items-center justify-center rounded-[5px] bg-[#05070D] ring-1 ring-white/10 ${className}`}
      style={{ width: size, height: size }}
      aria-hidden="true"
    >
      <svg
        width={Math.round(size * 0.78)}
        height={Math.round(size * 0.78)}
        viewBox="-64 -68 128 136"
        fill="none"
        xmlns="http://www.w3.org/2000/svg"
      >
        <defs>
          <linearGradient id={gradId} x1="0" y1="-58" x2="0" y2="58" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor={ready ? '#34D399' : '#2E7CFF'} />
            <stop offset="100%" stopColor={ready ? '#22D3EE' : '#22D3EE'} />
          </linearGradient>
        </defs>
        <polygon
          points="0,-58 50,-29 50,29 0,58 -50,29 -50,-29"
          stroke={`url(#${gradId})`}
          strokeWidth="11"
          strokeLinejoin="round"
        />
        <polyline
          points="-20,-20 0,0 -20,20"
          stroke={coreCol}
          strokeWidth="11"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <line
          x1="8"
          y1="20"
          x2="26"
          y2="20"
          stroke={coreCol}
          strokeWidth="11"
          strokeLinecap="round"
        />
      </svg>
    </span>
  );
}
