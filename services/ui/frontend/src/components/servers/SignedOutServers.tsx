import { docsPath } from "../../api/config";
import { Button } from "../../ui/Button";
import { Icon } from "../../ui/Icon";

type SignedOutServersProps = {
  onSignIn: () => void;
};

const POINTS = [
  {
    icon: "server" as const,
    title: "Server discovery",
    body: "Every MCP server your account can see, with its endpoint and status.",
  },
  {
    icon: "shield" as const,
    title: "Tool governance",
    body: "The trust level and side effect of each tool, and drift between what a server declares and what it serves.",
  },
  {
    icon: "activity" as const,
    title: "Runtime visibility",
    body: "Gateway decisions and usage for your servers and teams.",
  },
];

const STEPS = [
  { name: "Deploy", description: "Publish an MCP server" },
  { name: "Discover", description: "Browse its tools" },
  { name: "Govern", description: "Grant access to agents" },
  { name: "Observe", description: "Review allowed and denied calls" },
];

export function SignedOutServers({ onSignIn }: SignedOutServersProps) {
  return (
    <section className="landing" aria-labelledby="catalog-signed-out-title" data-testid="catalog-signed-out">
      <div className="landing-hero">
        <div className="landing-intro">
          <span className="landing-eyebrow">MCP Runtime platform</span>
          <h1 className="landing-title" id="catalog-signed-out-title">
            See what’s running. Govern every tool call.
          </h1>
          <p className="landing-lede">
            MCP Runtime runs Model Context Protocol (MCP) servers, the tools AI agents call, on Kubernetes. Publish
            servers, decide which agents can use which tools, and review every decision.
          </p>
          <div className="landing-actions">
            <Button variant="primary" icon="login" onClick={onSignIn} data-testid="landing-signin-button">
              Sign in to your workspace
            </Button>
            <a className="landing-doc-link" href={docsPath()} target="_blank" rel="noreferrer">
              Read the platform docs <span aria-hidden="true">↗</span>
            </a>
          </div>
          <p className="landing-signin-help" data-testid="landing-signin-help">
            Nothing is listed until you sign in: servers and tools are shown only to accounts that can use them.
            After signing in you can browse your servers, copy a client config and manage agent access. No account
            yet? Ask a platform administrator or team owner to add you. From a terminal, run{" "}
            <code>mcp-runtime auth login</code>.
          </p>
        </div>
        <div>
          <h2 className="landing-journey-heading">How it works</h2>
          <ol className="landing-journey" aria-label="MCP Runtime workflow">
            {STEPS.map((step, index) => (
              <li key={step.name}>
                <span>{String(index + 1).padStart(2, "0")}</span>
                <strong>{step.name}</strong>
                <span className="landing-journey-desc">{step.description}</span>
              </li>
            ))}
          </ol>
        </div>
      </div>

      <div className="landing-points">
        {POINTS.map((point) => (
          <div className="landing-point" key={point.title}>
            <h2>
              <Icon name={point.icon} size={15} />
              {point.title}
            </h2>
            <p>{point.body}</p>
          </div>
        ))}
      </div>
    </section>
  );
}
