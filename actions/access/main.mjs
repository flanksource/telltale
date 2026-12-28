import { appendFile } from "node:fs/promises";
import { archive, commandLine, fail, input, install, run, version } from "./telltale.mjs";

try {
  const command = commandLine();
  const telltale = input("telltale") || (await install({ tag: version(), name: archive(), directory: process.env.RUNNER_TEMP }));
  await appendFile(process.env.GITHUB_STATE, `telltale_binary=${telltale}\n`);
  run(telltale, command);
} catch (error) {
  fail(error);
}
