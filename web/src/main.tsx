import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { ApiError, setUnauthenticatedHandler } from "./api/client";
import { getEventStream } from "./api/events";
import { qk } from "./api/queries";
import { createAppRouter } from "./router";
import "./styles.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 10_000,
      refetchOnWindowFocus: true,
      retry: (count, error) => {
        // An answer from the server is final; only a failure to reach it is retried.
        if (error instanceof ApiError && error.status !== 0 && error.status < 500) return false;
        return count < 2;
      },
    },
  },
});

const router = createAppRouter(queryClient);

// A 401 on any call after sign-in means the session ended: drop what was
// cached for that user and go to the sign-in page.
setUnauthenticatedHandler(() => {
  if (queryClient.getQueryData(qk.me) === undefined) return;
  getEventStream(queryClient).stop();
  queryClient.clear();
  const here = router.state.location;
  if (here.pathname !== "/login" && here.pathname !== "/setup") {
    void router.navigate({ to: "/login", search: { next: here.href } });
  }
});

const root = document.getElementById("root");
if (!root) throw new Error("no #root element");
createRoot(root).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
