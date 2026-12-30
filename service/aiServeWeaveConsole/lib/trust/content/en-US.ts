import type { LegalEntity } from "../../legal/entity.ts";
import type { TrustDocument } from "../types.ts";

/** enUS is the English text of the data-security page, shown to every language without its own.
 *
 * enUS 是「数据安全」页面的英文正文，没有自己正文的界面语言都显示它。 */
export function enUS(e: LegalEntity): TrustDocument {
  const svc = e.serviceName;
  return {
    title: "Data security",
    headline: `How ${svc} handles your data`,
    summary:
      "We record only the metadata needed to run the service, bill for it and troubleshoot it. The prompts and model replies you send through the API are handled in memory only. They are not written to a database or to logs, and they are never used to train models.",
    flow: {
      heading: "What a request passes through",
      steps: [
        { id: "auth", title: "Authentication", body: "Your API key is checked against its hash, along with your quota and rate limits." },
        { id: "route", title: "Routing", body: "An upstream is chosen by model, node health and load." },
        { id: "model", title: "Model", body: "The request goes over an encrypted channel to the upstream serving that model, and the reply streams back to you." },
        { id: "meter", title: "Metering", body: "Token counts, duration and status are recorded for billing. Content is not." },
      ],
      note: "Along the whole path, request and response bodies are only handled in memory. The only thing written to the database is the step 4 metadata.",
    },
    glance: {
      heading: "At a glance",
      items: [
        { id: "no-content", title: "No conversation storage", body: "Prompts and replies from standard API calls are not written to the database or to logs." },
        { id: "no-training", title: "No training", body: "We never use your content to train, fine-tune or evaluate any model." },
        { id: "no-tracking", title: "No selling, no tracking", body: "We do not sell personal information. The site sets only a sign-in cookie and a language cookie, with no advertising or third-party analytics scripts." },
        { id: "hashed-secrets", title: "Secrets stored as hashes", body: "API keys and passwords are stored only as one-way hashes. An API key is shown in full once, when it is created." },
        { id: "no-session-files", title: "No session files on nodes", body: "When the Agent runs a local CLI, session persistence is off and each request gets its own temporary directory, deleted when it finishes." },
        { id: "open-source", title: "Open source", body: "The gateway, Agent, control plane and console are open source on GitHub, so you can check every statement here against the code." },
      ],
    },
    sections: [
      {
        id: "data-handling",
        heading: "Request and response content",
        blocks: [
          "Requests sent through the compatible APIs (OpenAI, Anthropic, Gemini and Ollama formats) are relayed to the upstream in memory. Their content is not stored as a business record in the database and is not written to logs.",
          "So that a conversation does not resend its whole history on every turn, the node serving it keeps recent conversation requests in memory. They are cleared within 10 minutes of their last use and are not written to disk.",
          "A request log entry holds only these fields: time, endpoint, model, status code, duration, request ID and the masked form of the API key used. A failed request also records an error code and error message for troubleshooting, never the request body.",
          "Content is stored only when you use one of these features:",
          [
            "The Responses API with store: true set explicitly. The turn's messages are kept so you can continue with previous_response_id, and are deleted after 30 days by default. Without store, or with store: false, nothing is kept.",
            "Asynchronous jobs and image workflows. Generated files are kept in object storage for you to download and are deleted after 30 days by default; previews and intermediate files after 24 hours. If you configure your own object storage, files go there and you set the retention.",
            "Studio. Conversations are saved so you can come back to them, and you can delete them at any time. Flow run records, including each step's inputs and results, are kept for 30 days by default.",
          ],
        ],
      },
      {
        id: "training",
        heading: "Model training",
        blocks: [
          "We do not use your content to train, fine-tune, distill or evaluate any model. Requests are forwarded to the upstream that serves the model you chose, and that upstream's own policies govern what it receives; see Service providers below.",
        ],
      },
      {
        id: "what-we-record",
        heading: "What we record",
        blocks: [
          "We keep only what is needed to provide and bill for the service:",
          [
            "Account: email address, display name, organization name, a one-way hash of your password, and the source IP address of a self-service sign-up.",
            "Request metadata: the fields listed under Request and response content.",
            "Usage and billing: the model and token counts of each call, credit movements, and orders (product, amount, currency, time, status and the payment partner's reference). Card and payment account details are collected directly by the payment partner; we never receive your full card number.",
            "Administrative audit: the time, actor and source IP address of actions such as signing in and creating or revoking API keys.",
            "Cookies: only two, an encrypted session cookie that keeps you signed in and a cookie that remembers your language.",
          ],
          "We do not sell personal information. The site uses no advertising cookies and embeds no third-party analytics or tracking scripts.",
        ],
      },
      {
        id: "retention",
        heading: "How long we keep it",
        blocks: ["These are the default retention periods. A background task removes expired data every hour, a whole partition at a time, so data may stay up to one partition period longer than listed (one day or about one month)."],
        table: {
          columns: ["Data", "Default retention"],
          rows: [
            ["Request logs (metadata)", "30 days"],
            ["Responses continuation turns (store: true only)", "30 days"],
            ["Job and workflow outputs", "30 days; previews and intermediate files 24 hours"],
            ["Studio flow run records", "30 days"],
            ["Studio conversations", "Until you delete them"],
            ["Usage records", "400 days"],
            ["Administrative audit logs", "400 days"],
            ["Account information", "While the account exists"],
            ["Billing records", "As long as tax and accounting law requires"],
          ],
        },
        after: ["To have data deleted sooner, or to access, export or correct your data, reach us as described under Contact."],
      },
      {
        id: "security",
        heading: "Security measures",
        blocks: [
          [
            "All traffic is encrypted with HTTPS. Compute nodes join through mutually authenticated mTLS tunnels; the Agent only makes outbound connections and opens no public ports.",
            "API keys and passwords are stored only as one-way hashes. A leaked key can be revoked at any time, and the revocation reaches every gateway replica.",
            "Third-party credentials you enter in the console, such as a Volcengine Ark key or your object storage secret, are encrypted with a master key, and the interface shows only their last four characters.",
            "API keys, authorization headers, full prompts and workflow JSON never appear in logs.",
            "A node runs only the services declared in its local allowlist. Even a compromised gateway cannot make a node reach an address that was not declared.",
            "When the Agent runs a local CLI such as Claude Code or Codex, session persistence is off, and each request uses its own temporary directory that is deleted as soon as it finishes.",
            "Administrative actions such as signing in and changing keys are written to an audit log, and sign-in sessions can be revoked at any time.",
          ],
          "No system is perfectly secure. If you find a security issue, tell us through the private channel below rather than opening a public issue.",
        ],
      },
      {
        id: "providers",
        heading: "Service providers",
        blocks: [
          [
            "Model upstreams and compute nodes: requests are forwarded to the upstream serving the model you chose (a model vendor's API, or a compute node connected to the platform) to be processed, and each handles what it receives under its own policies.",
            "Payment partners: they process payments and may act as Merchant of Record.",
            "Hosting and infrastructure providers: they run servers, databases and object storage on our behalf.",
          ],
          "Beyond what is needed to provide the service as described above, we share your information with no third party, and never for advertising or data trading.",
        ],
      },
      {
        id: "open-source",
        heading: "Commitments you can verify",
        blocks: [
          "The source code for the 7x-AI gateway, Agent, control plane and console is public on GitHub. Every statement on this page has a counterpart in the code: the request log fields, each default retention period and the flags the Agent launches CLIs with are all there for you to review.",
        ],
      },
      {
        id: "contact",
        heading: "Contact",
        blocks: [
          `For privacy or data-handling questions, or to access, export, correct or delete your data, email ${e.emailText}. We reply within 30 days and may need to verify your identity first.`,
          "Report security vulnerabilities privately with Report a vulnerability on the Security tab of the GitHub repository.",
          "This page explains our practices in plain language; the Privacy Policy is the legally binding text.",
        ],
      },
    ],
    githubLabel: "View the source on GitHub",
    privacyLabel: "Read the Privacy Policy",
  };
}
