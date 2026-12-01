// Homeflare mark: stacked bars in the celld-style green (placeholder until a real logo).
export function Logo({ size = 24 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" fill="#131312" />
      <g fill="#68c17a">
        <rect x="7" y="9" width="18" height="2.4" rx="1" />
        <rect x="7" y="13.6" width="18" height="2.4" rx="1" />
        <rect x="7" y="18.2" width="18" height="2.4" rx="1" />
        <rect x="7" y="22.8" width="11" height="2.4" rx="1" />
      </g>
    </svg>
  );
}
