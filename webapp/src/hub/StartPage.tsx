import { AppLink, CopyLink, deviceOf, Frame, InTheApp, NoIPhone, QRCode, Step } from "./parts";

/**
 * Where a code leads whoever opens it without the app, such as with the camera. The
 * code is in the address, so this page asks nobody for anything, and Clerk isn't in it.
 */
export function StartPage({ address = window.location.href }: { address?: string }) {
  const hasCode = new URL(address).hash.length > 1;
  const byLink = deviceOf() === "iphone";
  if (!hasCode) {
    return (
      <Frame>
        <Step title="There is no code in this link" focus={false}>
          <p className="text-sm leading-relaxed">A code comes from the page where you named your vault, and works for ten minutes.</p>
          <a href="/" className="text-primary underline underline-offset-4">Go to that page</a>
        </Step>
      </Frame>
    );
  }
  return (
    <Frame>
      <Step title="This code is for the Telltale vault app" focus={false}>
        <p className="text-sm leading-relaxed">It starts a new vault, works for ten minutes, and only for one phone. Don't pass it on.</p>
        {byLink ? <CopyLink link={address} primary /> : <><QRCode link={address} label="Code to start your vault" /><CopyLink link={address} /></>}
        <InTheApp byLink={byLink} />
        <p className="text-sm">You don't have it yet? <AppLink /></p>
        {!byLink && <NoIPhone />}
      </Step>
    </Frame>
  );
}
