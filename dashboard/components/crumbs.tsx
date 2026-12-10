import { createContext, useContext, type ReactNode } from "react";
import { createPortal } from "react-dom";

// Where a page's breadcrumbs go: the Shell's top bar. The Shell provides the
// element; PageHeader renders its crumbs into it.
export const CrumbsSlot = createContext<HTMLElement | null>(null);

export function Crumbs({ children }: { children: ReactNode }) {
  const slot = useContext(CrumbsSlot);
  return slot ? createPortal(children, slot) : <div className="mb-3">{children}</div>;
}
