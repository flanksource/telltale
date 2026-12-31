import { Clerk } from "@clerk/clerk-js";
import { ui } from "@clerk/ui";
import { shadcn } from "@clerk/ui/themes";
import type { OpenDoor, Person } from "./door";

const PATIENCE = 20_000;

/** Clerk's code is built into the page, so it changes only with a release. Its checks for robots still load scripts of Clerk's and Cloudflare's. */
export const openDoor: OpenDoor = async publishableKey => {
  const clerk = new Clerk(publishableKey);
  let timer: ReturnType<typeof setTimeout> | undefined;
  await Promise.race([
    clerk.load({
      ui,
      appearance: { theme: shadcn },
      signInUrl: "/sign-in",
      signUpUrl: "/",
      signInFallbackRedirectUrl: "/",
      signUpFallbackRedirectUrl: "/",
      afterSignOutUrl: "/",
      telemetry: false,
    }),
    new Promise((_, reject) => { timer = setTimeout(() => reject(new Error("Clerk did not answer in time")), PATIENCE); }),
  ]).finally(() => clearTimeout(timer));

  let person: Person | null = null;
  const look = () => {
    const { user, session } = clerk;
    // Clerk's form still asks a pending one for something, such as an organization.
    if (!user || !session || session.status === "pending") person = null;
    else if (person?.id !== user.id) {
      person = {
        id: user.id,
        name: user.primaryEmailAddress?.emailAddress ?? user.fullName ?? "Signed in",
        token: async () => {
          const token = await clerk.session?.getToken();
          if (!token) throw new Error("Nobody is signed in any more");
          return token;
        },
      };
    }
  };
  look();
  return {
    person: () => person,
    watch: changed => clerk.addListener(() => { look(); changed(); }),
    show: (form, at) => {
      if (clerk.session?.currentTask?.key === "choose-organization") {
        clerk.mountTaskChooseOrganization(at, { redirectUrlComplete: "/" });
        return () => clerk.unmountTaskChooseOrganization(at);
      }
      if (form === "sign-up") {
        clerk.mountSignUp(at, { routing: "hash", signInUrl: "/sign-in" });
        return () => clerk.unmountSignUp(at);
      }
      clerk.mountSignIn(at, { routing: "hash", signUpUrl: "/", withSignUp: false });
      return () => clerk.unmountSignIn(at);
    },
    signOut: () => clerk.signOut({ redirectUrl: "/" }),
  };
};
