import { fail, input, run } from "./telltale.mjs";

// Without grants, the first step gave everything back itself or got nothing.
if (process.env.STATE_telltale_grants) {
  try {
    run(process.env.STATE_telltale_binary, ["access", "github-actions", "--release", "--broker", input("broker")]);
  } catch (error) {
    fail(error);
  }
}
