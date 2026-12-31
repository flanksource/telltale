import { useEffect, useRef, useState, type ReactNode } from "react";
import { QRCodeSVG } from "qrcode.react";
import { Button, Section } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { UiLock } from "@flanksource/clicky-ui/icons";
import { ExternalLink } from "../setup/parts";
import type { App } from "./api";

const DOCS = "https://github.com/flanksource/telltale/blob/main/docs";
export const GUIDES = {
  docs: `${DOCS}/vault.md`,
  mac: `${DOCS}/install.md#install-the-macos-package`,
  linux: `${DOCS}/install.md#install-a-release`,
  app: `${DOCS}/vault/apps.md#build-the-iphone-app`,
  own: `${DOCS}/tutorials/first-vault.md`,
  administrators: `${DOCS}/vault.md#change-who-administers`,
  devices: `${DOCS}/vault.md#let-a-device-join`,
  service: `${DOCS}/vault.md#set-up-an-organization`,
  secret: `${DOCS}/vault.md#set-up-the-network`,
};

export type Device = "iphone" | "android" | "other";

export function deviceOf(agent = navigator.userAgent): Device {
  if (/iPhone|iPod/.test(agent)) return "iphone";
  return /Android/.test(agent) ? "android" : "other";
}

export function Frame({ aside, wide = false, children }: { aside?: ReactNode; wide?: boolean; children: ReactNode }) {
  return (
    <div className="min-h-full bg-background text-foreground">
      <header className="border-b border-border">
        <div className="mx-auto flex min-h-14 max-w-5xl flex-wrap items-center justify-between gap-x-4 gap-y-1 px-4 py-2">
          <span className="flex items-center gap-2 font-semibold"><UiLock aria-hidden className="text-primary" /> Telltale vault</span>
          {aside}
        </div>
      </header>
      <main className={`mx-auto px-4 py-8 sm:py-12 ${wide ? "max-w-5xl" : "max-w-lg"}`}>{children}</main>
      <footer className={`mx-auto flex flex-wrap gap-x-6 gap-y-2 px-4 pb-8 text-sm ${wide ? "max-w-5xl" : "max-w-lg"}`}>
        <AppLink>Install on iPhone, Mac or Linux</AppLink>
        <ExternalLink href={GUIDES.docs}>Docs</ExternalLink>
      </footer>
    </div>
  );
}

/** One thing to do. Its heading gets the focus, except on the page that somebody opened. */
export function Step({ title, count, focus = true, children }: { title: string; count?: string; focus?: boolean; children: ReactNode }) {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { if (focus) heading.current?.focus(); }, [focus]);
  return (
    <section className="space-y-6">
      <header className="space-y-1">
        {count && <p className="text-sm text-muted-foreground">{count}</p>}
        <h1 ref={heading} tabIndex={-1} className="text-balance text-2xl font-semibold tracking-tight outline-none">{title}</h1>
      </header>
      {children}
    </section>
  );
}

/** What the hub can and can't do, word for word as in the app. */
export function Promises() {
  return (
    <div className="space-y-3 rounded-lg border border-border bg-muted/40 p-4 text-sm leading-relaxed">
      <p><strong>Telltale can't open or use your secrets, or approve anything for you.</strong> Your keys stay in your phone.</p>
      <p><strong>Telltale can read your vault's record:</strong> names, rules, requests and their reasons.</p>
    </div>
  );
}

export function Problem({ children, onRetry, retry = "Try again" }: { children: ReactNode; onRetry?: () => void; retry?: string }) {
  return (
    <div role="alert" className="space-y-3">
      <Callout variant="caution" label="That didn't work">{children}</Callout>
      {onRetry && <Button type="button" variant="outline" onClick={onRetry}>{retry}</Button>}
    </div>
  );
}

export function QRCode({ link, label }: { link: string; label: string }) {
  return (
    // White in dark mode too: a camera needs dark squares on a light ground.
    <div className="mx-auto w-fit rounded-xl border border-border bg-white p-2">
      <QRCodeSVG value={link} size={240} marginSize={3} level="M" title={label} className="h-auto max-w-full" />
    </div>
  );
}

export function CopyLink({ link, primary = false }: { link: string; primary?: boolean }) {
  const [said, setSaid] = useState("");
  const copy = () => {
    navigator.clipboard.writeText(link).then(
      () => setSaid("Copied. Now go to the app."),
      () => setSaid("Your browser didn't allow that. Hold the link below to copy it."),
    );
  };
  return (
    <div className="space-y-2 text-center">
      <Button type="button" variant={primary ? "default" : "outline"} size={primary ? "lg" : "default"} className={primary ? "w-full" : ""} onClick={copy}>Copy the link for the app</Button>
      <p role="status" className="text-sm text-muted-foreground">{said}</p>
      {said.startsWith("Your browser") && <code className="block select-all break-all rounded-md bg-muted p-2 text-xs">{link}</code>}
    </div>
  );
}

/** What to do in the app, in its own words. */
export function InTheApp({ byLink }: { byLink: boolean }) {
  return (
    <ol className="list-decimal space-y-2 pl-5 text-sm leading-relaxed marker:text-muted-foreground">
      <li>Open the Telltale vault app on your iPhone, and choose <strong>Create a vault</strong>.</li>
      <li>{byLink ? <>Paste the link where it says <strong>Or paste its link</strong>.</> : <>Choose <strong>Scan the code</strong>, and point your iPhone here.</>}</li>
      <li>Use Face ID or Touch ID. Your iPhone makes your keys, and your vault starts.</li>
    </ol>
  );
}

export function Registered() {
  return <p className="text-sm leading-relaxed text-muted-foreground">This is a development version. It installs only on iPhones that we registered, with iOS 17 or later.</p>;
}

export function InstallCode({ app, origin = window.location.origin }: { app: App; origin?: string }) {
  return (
    <div className="space-y-3">
      <p className="text-sm leading-relaxed">Point your iPhone's camera here to install the app.</p>
      <QRCode link={`${origin}/app`} label="Code to install the app" />
      {!app.testFlight && <Registered />}
    </div>
  );
}

/** How to get the app, without a second code in sight of a camera that should see another. */
export function GetApp({ app, isClosed = false }: { app: App | undefined; isClosed?: boolean }) {
  if (!app) return <NoAppYet />;
  const how = deviceOf() === "iphone" ? <p className="text-sm"><AppLink /></p> : <InstallCode app={app} />;
  return isClosed ? <Section title="I don't have the app yet" defaultOpen={false}>{how}</Section> : how;
}

/** Opens beside the page, which can have a code that works only for some minutes. */
export function AppLink({ children = "Get the app" }: { children?: ReactNode }) {
  return <a href="/app" target="_blank" rel="noreferrer" className="text-primary underline underline-offset-4">{children}</a>;
}

export function NoAppYet() {
  return (
    <Callout variant="note" label="The app">
      The Telltale vault app isn't in the App Store yet. For now, <ExternalLink href={GUIDES.app}>build it from its source</ExternalLink>, which takes a Mac with Xcode.
    </Callout>
  );
}

export function NoIPhone() {
  return (
    <Section title="I have no iPhone" defaultOpen={false}>
      <div className="space-y-2 text-sm leading-relaxed">
        <p>Then you can't start a vault here yet. There is no app for Android, and the Mac app can't create a vault with this page yet.</p>
        <p>You can run a vault on a server of your own instead, with the <code>telltale</code> command. <ExternalLink href={GUIDES.own}>See how</ExternalLink>.</p>
      </div>
    </Section>
  );
}
