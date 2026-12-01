import type { ReactNode } from "react";
import { LayerCard, Text } from "@cloudflare/kumo";
import { Logo } from "../components/logo";

export function AuthLayout(props: { title: string; description: ReactNode; children: ReactNode }) {
  return (
    <div className="flex min-h-full items-center justify-center bg-kumo-canvas px-4 py-12">
      <div className="w-full max-w-md">
        <div className="mb-6 flex items-center justify-center gap-2">
          <Logo size={32} />
          <span className="text-xl font-semibold text-kumo-default">Homeflare</span>
        </div>
        <LayerCard>
          <LayerCard.Secondary>
            <Text variant="heading3" as="h1">
              {props.title}
            </Text>
          </LayerCard.Secondary>
          <LayerCard.Primary>
            <div className="mb-4 text-sm text-kumo-subtle">{props.description}</div>
            {props.children}
          </LayerCard.Primary>
        </LayerCard>
      </div>
    </div>
  );
}
