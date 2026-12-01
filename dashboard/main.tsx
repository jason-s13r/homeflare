import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Toasty, TooltipProvider } from "@cloudflare/kumo";
import "./theme.css";
import { App } from "./app";
import { toasts } from "./lib";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <Toasty toastManager={toasts}>
      <TooltipProvider>
        <App />
      </TooltipProvider>
    </Toasty>
  </StrictMode>,
);
