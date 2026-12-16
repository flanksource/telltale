import { StrictMode, useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ErrorWrapper } from "@flanksource/clicky-ui/components";
import { DensityProvider, ThemeProvider } from "@flanksource/clicky-ui/hooks";
import App from "./App";
import { APP_QUERY_DEFAULTS } from "./queryClient";

/** The application with its providers. The outermost boundary is the last resort: a throw outside every page boundary shows the shared full-page failure instead of a blank document. */
export default function Root() {
  const [client] = useState(() => new QueryClient({ defaultOptions: APP_QUERY_DEFAULTS }));
  return (
    <StrictMode>
      <ErrorWrapper>
        <ThemeProvider><DensityProvider><QueryClientProvider client={client}>
          <App />
        </QueryClientProvider></DensityProvider></ThemeProvider>
      </ErrorWrapper>
    </StrictMode>
  );
}
