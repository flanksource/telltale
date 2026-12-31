import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { ErrorWrapper } from "@flanksource/clicky-ui/components";
import { DensityProvider, ThemeProvider } from "@flanksource/clicky-ui/hooks";
import "../styles.css";
import "@flanksource/clicky-ui/styles.css";
import { AccountPage } from "./AccountPage";
import { AppPage } from "./AppPage";
import { StartPage } from "./StartPage";

const root = document.getElementById("root");
if (!root) throw new Error("Missing application root");

// Clerk is only loaded where somebody signs in, and never where the address has a code.
const { pathname } = window.location;
const page = pathname === "/start" ? <StartPage />
  : pathname === "/app" ? <AppPage />
  : <AccountPage openDoor={async key => (await import("./clerk")).openDoor(key)} />;

createRoot(root).render(
  <StrictMode><ErrorWrapper><ThemeProvider defaultTheme="system"><DensityProvider>{page}</DensityProvider></ThemeProvider></ErrorWrapper></StrictMode>,
);
