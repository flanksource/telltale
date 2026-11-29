import type { DefaultOptions } from "@tanstack/react-query";
import { retryTransient } from "./traces/api";

/** The query defaults of the application; the tests build their client from the same object, so they see the retries a user would. */
export const APP_QUERY_DEFAULTS: DefaultOptions = { queries: { retry: retryTransient } };
