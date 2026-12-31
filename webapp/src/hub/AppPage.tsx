import { useState, type ReactNode } from "react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { Loading } from "@flanksource/clicky-ui/components";
import { pageSettings, type App } from "./api";
import { ExternalLink } from "../setup/parts";
import { deviceOf, Frame, GUIDES, InstallCode, NoAppYet, Problem, Registered, Step } from "./parts";

const MAC_APP = "https://github.com/flanksource/telltale/releases?q=apple-v";

function System({ name, children }: { name: string; children: ReactNode }) {
  return <section className="space-y-3 border-t border-border pt-6 text-sm leading-relaxed"><h2 className="text-lg font-semibold">{name}</h2>{children}</section>;
}

const Brew = () => <code className="block select-all overflow-x-auto rounded-md bg-muted p-3 text-xs">brew install flanksource/tap/telltale</code>;

function Computers() {
  return (
    <>
      <System name="Mac">
        <p><ExternalLink href={MAC_APP}>Download the Mac app</ExternalLink>: choose <code>telltale_macos.pkg</code> of the newest release there. It also installs the <code>telltale</code> command. <ExternalLink href={GUIDES.mac}>How it installs</ExternalLink>.</p>
        <p>For the command alone, use Homebrew:</p>
        <Brew />
      </System>
      <System name="Linux">
        <p>There is the <code>telltale</code> command, and no app. With Homebrew:</p>
        <Brew />
        <p>Or <ExternalLink href={GUIDES.linux}>Download an archive</ExternalLink> and check it.</p>
      </System>
      <System name="Windows">
        <p>There is no version for Windows yet.</p>
      </System>
    </>
  );
}

const BUTTON = "block rounded-md px-4 py-3 text-center font-medium";
const PRIMARY = `${BUTTON} bg-primary text-primary-foreground`;

/** A development build. An iPhone installs it by itself, and a Mac over a cable. */
function File({ app, origin }: { app: App; origin: string }) {
  if (deviceOf() !== "iphone") {
    return (
      <div className="space-y-3">
        <p><ExternalLink href={app.url!}>Download the .ipa file</ExternalLink> of version {app.version} to install it over a cable, on a Mac with Xcode{app.testFlight ? ". Only iPhones that we registered take it" : ""}:</p>
        <code className="block select-all overflow-x-auto rounded-md bg-muted p-3 text-xs">xcrun devicectl device install app --device &lt;name&gt; &lt;file&gt;</code>
      </div>
    );
  }
  return (
    <div className="space-y-4">
      <a href={`itms-services://?action=download-manifest&url=${encodeURIComponent(`${origin}/app/manifest.plist`)}`} className={app.testFlight ? `${BUTTON} border border-border` : PRIMARY}>Install version {app.version}</a>
      <Registered />
      <ol className="list-decimal space-y-2 pl-5 text-sm leading-relaxed marker:text-muted-foreground">
        <li>Choose <strong>Install</strong> when your iPhone asks. The app appears on your Home Screen.</li>
        <li>Open <strong>Settings › Privacy &amp; Security › Developer Mode</strong>, turn it on, and restart.</li>
        <li>Go back to where you were, and start your vault.</li>
      </ol>
    </div>
  );
}

function Install({ app, origin }: { app: App; origin: string }) {
  const isPhone = deviceOf() === "iphone";
  return (
    <div className="space-y-6">
      {!isPhone && <InstallCode app={app} origin={origin} />}
      {app.testFlight && isPhone && (
        <div className="space-y-3">
          <a href={app.testFlight} className={PRIMARY}>Install with TestFlight</a>
          <p className="text-muted-foreground">TestFlight is Apple's app for test versions. If you don't have it yet, the link offers it first.</p>
        </div>
      )}
      {app.url && <File app={app} origin={origin} />}
    </div>
  );
}

function Systems({ origin }: { origin: string }) {
  const settings = useQuery({ queryKey: ["page"], queryFn: pageSettings });
  const iPhone = () => {
    if (settings.error) return <Problem onRetry={() => void settings.refetch()}>{settings.error.message}</Problem>;
    if (!settings.data) return <Loading variant="centered" label="One moment" />;
    return settings.data.app ? <Install app={settings.data.app} origin={origin} /> : <NoAppYet />;
  };
  return (
    <Step title="Install Telltale" focus={false}>
      <p className="text-sm leading-relaxed">You start a vault with an iPhone. <ExternalLink href={GUIDES.docs}>The docs</ExternalLink> say what else you can do with one.</p>
      <System name="iPhone">{iPhone()}</System>
      <Computers />
    </Step>
  );
}

/** How to install Telltale. Nobody has to sign in for it. */
export function AppPage({ origin = window.location.origin }: { origin?: string }) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false, networkMode: "always" } } }));
  return <QueryClientProvider client={client}><Frame><Systems origin={origin} /></Frame></QueryClientProvider>;
}
