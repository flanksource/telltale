# Codes from Gmail

Tries [the policy for one-time codes](../../examples/access-proxy/gmail-codes.yaml) against Google's Gmail MCP server. The hub's `oauth` operation and the access gateway run in this one process, so it needs no tailnet, broker or cluster.

Use a test inbox at `gmail.com`. The login is encrypted, but its key is in a file beside it, so whoever can read your files can read that inbox.

1. Signed in to Google as the test inbox, open [personal mode for a Desktop app](https://console.cloud.google.com/auth/overview/personal?apis=ws,wsmcp,tasksmcp&clientType=desktop&isAgent=true). Leave **Use this client for an AI-powered agent** selected, and download the client as JSON.
2. Sign in. The command prints a page to open, and never a token:

   ```sh
   go run ./e2e/gmail-codes sign-in --client ~/Downloads/client_secret.json
   ```

3. Send the test inbox an email with six digits in its first line, and within 15 minutes name its sender:

   ```sh
   go run ./e2e/gmail-codes try --sender you@example.com
   ```

`try` lists the tools that an agent sees, searches for all mail, and tries to send a message. It should print `search_threads`, only the codes of that sender, and a refusal. The gateway's log goes to stderr. If Gmail answers in a form that the policy can't read, the command prints the names of the fields and none of their contents.

Run `try` again after more than a week, to see whether Google still renews the login. To end the trial, delete the downloaded file and `telltale/gmail-codes` in your settings folder (`~/Library/Application Support` on a Mac), and remove the app from [your Google Account](https://myaccount.google.com/connections).
