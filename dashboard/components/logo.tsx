// Homeflare's mark: a roof over a flame (home + flare), in the celld-style
// green. Also dashboard/public/favicon.svg.
export function Logo({ size = 24 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" aria-hidden="true">
      <rect width="32" height="32" rx="7" fill="#131312" />
      <path d="M6.5 15.5 16 7.5l9.5 8" fill="none" stroke="#68c17a" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round" />
      <path
        d="M16 12.8c2.9 3.1 4.8 5.5 4.8 8.1a4.8 4.8 0 0 1-9.6 0c0-1.5.7-2.9 1.8-4.2.3 1.3 1 2.1 1.9 2.4-.3-2.2.1-4.3 1.1-6.3z"
        fill="#68c17a"
      />
    </svg>
  );
}
