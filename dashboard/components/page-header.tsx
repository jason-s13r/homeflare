import type { ReactNode } from "react";
import { Text } from "@cloudflare/kumo";
import { Crumbs } from "./crumbs";

export function PageHeader(props: { title: ReactNode; description?: ReactNode; actions?: ReactNode; above?: ReactNode }) {
  return (
    <div className="mb-4 md:mb-6">
      {props.above && <Crumbs>{props.above}</Crumbs>}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <Text variant="heading2" as="h1">
            {props.title}
          </Text>
          {props.description && <div className="mt-1 text-sm text-kumo-subtle">{props.description}</div>}
        </div>
        {props.actions && <div className="flex flex-wrap items-center gap-2">{props.actions}</div>}
      </div>
    </div>
  );
}
