import { Link } from "wouter";
import { Badge } from "@cloudflare/kumo";

/** A workerd pool, as a tag: links to it on the Pools page. */
export function PoolTag({ pool }: { pool?: string }) {
  if (!pool) return null;
  return (
    <Link href={`/pools#${encodeURIComponent(pool)}`} title={`In the workerd pool ${pool}`}>
      <Badge variant="outline" className="ml-2">
        pool: {pool}
      </Badge>
    </Link>
  );
}
