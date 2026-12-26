import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "./api";
import { App } from "./App";
import { SecureMessagePage } from "./components/SecureMessage";
import { currentPath } from "./router";
import "./styles.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // Client errors (not found, forbidden, ...) won't go away by retrying.
      retry: (count, err) => !(err instanceof ApiError && err.status >= 400 && err.status < 500) && count < 2,
      refetchOnWindowFocus: true,
    },
  },
});

// Recipients of secure messages open /secure/<token> from an email; the page
// works without signing in.
const secureToken = /^\/secure\/([A-Za-z0-9_-]+)\/?$/.exec(currentPath())?.[1];

function render() {
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        {secureToken ? <SecureMessagePage token={secureToken} /> : <App />}
      </QueryClientProvider>
    </StrictMode>,
  );
}

// "vite build --mode demo" builds a demo that runs without a server.
if (import.meta.env.MODE === "demo") {
  import("./demo").then((demo) => {
    if (demo.installDemo()) render();
  });
} else {
  render();
}
