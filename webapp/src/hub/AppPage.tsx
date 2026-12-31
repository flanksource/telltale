import { useState, type ReactNode } from "react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { Loading } from "@flanksource/clicky-ui/components";
import { pageSettings } from "./api";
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

function Install({ version, origin }: { version: string; origin: string }) {
  if (deviceOf() !== "iphone") return <InstallCode origin={origin} />;
  return (
    <div className="space-y-4">
      <a href={`itms-services://?action=download-manifest&url=${encodeURIComponent(`${origin}/app/manifest.plist`)}`} className="block rounded-md bg-primary px-4 py-3 text-center font-medium text-primary-foreground">Install version {version}</a>
      <Registered />
      <ol className="list-decimal space-y-2 pl-5 text-sm leading-relaxed marker:text-muted-foreground">
        <li>Choose <strong>Install</strong> when your iPhone asks. The app appears on your Home Screen.</li>
        <li>Open <strong>Settings › Privacy &amp; Security › Developer Mode</strong>, turn it on, and restart.</li>
        <li>Go back to where you were, and start your vault.</li>
      </ol>
    </div>
  );
}

function App({ origin }: { origin: string }) {
  const settings = useQuery({ queryKey: ["page"], queryFn: pageSettings });
  const iPhone = () => {
    if (settings.error) return <Problem onRetry={() => void settings.refetch()}>{settings.error.message}</Problem>;
    if (!settings.data) return <Loading variant="centered" label="One moment" />;
    return settings.data.app ? <Install version={settings.data.app} origin={origin} /> : <NoAppYet />;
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
  return <QueryClientProvider client={client}><Frame><App origin={origin} /></Frame></QueryClientProvider>;
}
