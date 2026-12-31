import { useEffect, useState, useSyncExternalStore } from "react";
import { useMutation } from "@tanstack/react-query";
import { Button, Loading, Section } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import type { Account, Code, Vault } from "./api";
import type { Name } from "./NameStep";
import { CopyLink, deviceOf, GetApp, InTheApp, NoIPhone, Problem, QRCode, Step } from "./parts";

function useSecondsLeft(code: Code) {
  const [left, setLeft] = useState(code.seconds);
  useEffect(() => {
    const until = Date.now() + code.seconds * 1000;
    const tick = () => setLeft(Math.max(0, Math.ceil((until - Date.now()) / 1000)));
    tick();
    const timer = setInterval(tick, 1000);
    return () => clearInterval(timer);
  }, [code]);
  return left;
}

function useIsVisible() {
  return useSyncExternalStore(changed => {
    document.addEventListener("visibilitychange", changed);
    return () => document.removeEventListener("visibilitychange", changed);
  }, () => document.visibilityState === "visible");
}

const clock = (seconds: number) => `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;

/** The code as this device can use it: to scan from another one, or to copy to the app. */
function ForDevice({ link }: { link: string }) {
  const code = <QRCode link={link} label="Code to start your vault" />;
  if (deviceOf() !== "iphone") return code;
  return (
    <div className="space-y-3">
      <CopyLink link={link} primary />
      <Section title="Scan it with another iPhone" defaultOpen={false}>{code}</Section>
    </div>
  );
}

export function ScanStep({ account, name, code, vault, app, look, onCode, onBack }: {
  account: Account;
  name: Name;
  code: Code;
  /** What the hub has of it, which says whether a phone took the code. */
  vault: Vault | undefined;
  /** The version of the app that the hub has. */
  app: string | undefined;
  /** Asks the hub again, and gives what it says now. */
  look: () => Promise<Vault | undefined>;
  onCode: (code: Code) => void;
  onBack: () => void;
}) {
  const left = useSecondsLeft(code);
  const isVisible = useIsVisible();
  const device = deviceOf();
  const renew = useMutation({
    mutationFn: async () => {
      // A phone can have used the code at the last moment, and then the name is taken.
      const now = await look();
      return now?.state === "begun" || now?.state === "confirmed" ? null : account.code(name);
    },
    onSuccess: next => { if (next) onCode(next); },
  });
  const { mutate, status } = renew;
  // Only for somebody who looks, so that a forgotten tab doesn't hold a name.
  useEffect(() => { if (left === 0 && isVisible && status === "idle") mutate(); }, [left, isVisible, status, mutate]);
  const isClaimed = vault?.state === "claimed";
  return (
    <Step title={isClaimed ? "Finish on your iPhone" : `Start ${name.organization} with your iPhone`} count="Step 2 of 3">
      {renew.isError ? <Problem onRetry={() => mutate()}>{renew.error.message}</Problem>
        : left === 0 ? <Loading label="Making a new code" />
        : isClaimed ? <p className="text-sm leading-relaxed">A phone has the code. Once it has made your keys, this page shows two words and a number to compare.</p>
        : <ForDevice link={code.link} />}
      <p role="status" className="sr-only">{isClaimed ? "A phone has the code. Finish there." : ""}</p>
      {!isClaimed && left > 0 && !renew.isError && (
        <p className="text-center text-sm text-muted-foreground">Works for <span className="tabular-nums">{clock(left)}</span>. Then a new code replaces it by itself.</p>
      )}
      {isClaimed ? (
        <Callout variant="warning" label="Not your phone?">
          Then somebody else has your code. Get a new one, and theirs stops working.
        </Callout>
      ) : <InTheApp byLink={device === "iphone"} />}
      <div className="flex flex-wrap gap-2">
        {isClaimed && <Button type="button" variant="outline" loading={renew.isPending} onClick={() => mutate()}>Get a new code</Button>}
        <Button type="button" variant="ghost" onClick={onBack}>Choose another name</Button>
      </div>
      {!isClaimed && <><GetApp version={app} isClosed />{device !== "iphone" && <NoIPhone />}</>}
    </Step>
  );
}
