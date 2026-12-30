import {
  type FormEvent,
  type ReactNode,
  createContext,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";
import { Link, Navigate, Route, Routes, useLocation } from "react-router-dom";
import { HttpPayguardApi, type PayguardApi } from "./api";
import { PaymentDetailPage } from "./pages/PaymentDetailPage";
import { PaymentsPage } from "./pages/PaymentsPage";

type Theme = "system" | "light" | "dark";

interface AppContextValue {
  api: PayguardApi;
  isDemo: boolean;
}
const AppContext = createContext<AppContextValue | null>(null);

export function usePayguard(): AppContextValue {
  const context = useContext(AppContext);
  if (!context) throw new Error("usePayguard must be used inside App");
  return context;
}

function useTheme(): [Theme, (theme: Theme) => void] {
  const [theme, setTheme] = useState<Theme>(() => {
    const stored = localStorage.getItem("payguard-theme");
    return stored === "light" || stored === "dark" || stored === "system"
      ? stored
      : "system";
  });

  useEffect(() => {
    const media = window.matchMedia("(prefers-color-scheme: dark)");
    const applyTheme = () => {
      document.documentElement.dataset.theme =
        theme === "system" ? (media.matches ? "dark" : "light") : theme;
    };
    applyTheme();
    media.addEventListener("change", applyTheme);
    localStorage.setItem("payguard-theme", theme);
    return () => media.removeEventListener("change", applyTheme);
  }, [theme]);

  return [theme, setTheme];
}

function ThemeControl({
  theme,
  setTheme,
}: {
  theme: Theme;
  setTheme: (theme: Theme) => void;
}) {
  return (
    <label className="theme-control">
      <span>Theme</span>
      <select
        aria-label="Theme"
        value={theme}
        onChange={(event) => {
          const value = event.target.value;
          if (value === "system" || value === "light" || value === "dark") {
            setTheme(value);
          }
        }}
      >
        <option value="system">System</option>
        <option value="light">Light</option>
        <option value="dark">Dark</option>
      </select>
    </label>
  );
}

function LockScreen({
  theme,
  setTheme,
  locked,
  onConnect,
}: {
  theme: Theme;
  setTheme: (theme: Theme) => void;
  locked: boolean;
  onConnect: (token: string, demo: boolean) => void;
}) {
  const [token, setToken] = useState("");
  const [showToken, setShowToken] = useState(false);
  const [formError, setFormError] = useState("");

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!token.trim()) {
      setFormError("Enter a bearer token to connect.");
      return;
    }
    setFormError("");
    const value = token.trim();
    onConnect(value, value === "payguard-local-demo");
  }

  return (
    <main className="lock-screen">
      <div className="lock-topbar">
        <Brand />
        <ThemeControl theme={theme} setTheme={setTheme} />
      </div>
      <section className="lock-card" aria-labelledby="connect-title">
        <span className="eyebrow">PAYGUARD OPERATIONS</span>
        <h1 id="connect-title">{locked ? "Console locked" : "Connect to Payguard"}</h1>
        <p>
          {locked
            ? "Your token was rejected. Protected payment data is no longer shown."
            : "Enter an API bearer token, or use the local demo data to explore the console."}
        </p>
        <form onSubmit={submit} className="token-form">
          <label htmlFor="api-token">Bearer token</label>
          <div className="token-input-row">
            <input
              autoComplete="off"
              id="api-token"
              onChange={(event) => setToken(event.target.value)}
              placeholder="Paste token"
              type={showToken ? "text" : "password"}
              value={token}
            />
            <button
              className="button button-quiet"
              onClick={() => setShowToken((value) => !value)}
              type="button"
            >
              {showToken ? "Hide" : "Show"}
            </button>
          </div>
          {formError && <p className="field-error" role="alert">{formError}</p>}
          <button className="button button-primary full-width" type="submit">
            Connect
          </button>
        </form>
        <div className="lock-divider"><span>or</span></div>
        <button
          className="button button-secondary full-width"
          onClick={() => onConnect("payguard-local-demo", true)}
          type="button"
        >
          Open local demo
        </button>
        <p className="privacy-note">
          Tokens stay in memory for this tab and are cleared when you disconnect.
        </p>
      </section>
    </main>
  );
}

function Brand() {
  return (
    <Link aria-label="Payguard home" className="brand" to="/payments">
      <span aria-hidden="true" className="brand-mark">P</span>
      <span>payguard</span>
    </Link>
  );
}

const navigation = [
  { label: "Payments", path: "/payments", icon: "payments", enabled: true },
  { label: "Needs review", path: "/review-queue", icon: "review", enabled: false },
  { label: "Reconciliation", path: "/reconciliation", icon: "reconcile", enabled: false },
  { label: "Replay", path: "/replay", icon: "replay", enabled: false },
  { label: "Health", path: "/health", icon: "health", enabled: false },
  { label: "Configuration", path: "/config", icon: "config", enabled: false },
];

function NavigationIcon({
  name,
}: {
  name: (typeof navigation)[number]["icon"];
}) {
  const common = {
    "aria-hidden": true as const,
    className: "nav-icon",
    fill: "none",
    stroke: "currentColor",
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
    strokeWidth: 1.6,
    viewBox: "0 0 16 16",
  };
  switch (name) {
    case "payments":
      return <svg {...common}><rect height="11" rx="1.5" width="12" x="2" y="2.5" /><path d="M2 6h12M5 8.5h2M5 11h6" /></svg>;
    case "review":
      return <svg {...common}><path d="m8 1.7 6.3 6.3L8 14.3 1.7 8z" /><path d="M8 5v3.4M8 10.8h.01" /></svg>;
    case "reconcile":
      return <svg {...common}><path d="M2 5h11l-2-2M14 11H3l2 2" /><path d="M13 5 11 7M3 11l2-2" /></svg>;
    case "replay":
      return <svg {...common}><path d="M13.5 7A5.6 5.6 0 0 0 3 4.2L1.8 5.5M2 2.5v3h3M2.5 9a5.6 5.6 0 0 0 10.5 2.8l1.2-1.3M14 13.5v-3h-3" /></svg>;
    case "health":
      return <svg {...common}><path d="M1.5 8h3l1.6-4 3.2 8 1.7-4h3.5" /></svg>;
    case "config":
      return <svg {...common}><circle cx="8" cy="8" r="2.3" /><path d="M8 1.8v1.3m0 9.8v1.3m6.2-6.2h-1.3m-9.8 0H1.8m10.6-4.4-.9.9m-7 7-.9.9m8.8 0-.9-.9m-7-7-.9-.9" /></svg>;
  }
}

function Shell({
  theme,
  setTheme,
  children,
  isDemo,
  onDisconnect,
}: {
  theme: Theme;
  setTheme: (theme: Theme) => void;
  children: ReactNode;
  isDemo: boolean;
  onDisconnect: () => void;
}) {
  const location = useLocation();
  return (
    <div className="app-shell">
      <aside className="side-rail">
        <Brand />
        <div className="workspace-label">WORKSPACE</div>
        <nav aria-label="Main navigation" className="main-navigation">
          {navigation.map((item) =>
            item.enabled ? (
              <Link
                aria-current={location.pathname === item.path ? "page" : undefined}
                className={`nav-item ${location.pathname === item.path ? "active" : ""}`}
                key={item.path}
                to={item.path}
              >
                <NavigationIcon name={item.icon} />
                {item.label}
              </Link>
            ) : (
              <span
                aria-disabled="true"
                className="nav-item nav-item-disabled"
                key={item.path}
                title="Available in a later phase"
              >
                <NavigationIcon name={item.icon} />
                {item.label}
                <span className="nav-soon">Soon</span>
              </span>
            ),
          )}
        </nav>
        <div className="rail-footer">
          <span className="connection-dot" aria-hidden="true" />
          <span>{isDemo ? "Local demo data" : "API connected"}</span>
        </div>
      </aside>
      <div className="workspace">
        <header className="topbar">
          <div className="topbar-context">
            <span className={`environment-tag ${isDemo ? "demo" : "live"}`}>
              {isDemo ? "DEMO" : "CONNECTED"}
            </span>
            <span className="topbar-caption">
              {isDemo ? "Fixture data · no payments are sent" : "Payguard API"}
            </span>
          </div>
          <div className="topbar-actions">
            <ThemeControl theme={theme} setTheme={setTheme} />
            <button className="button button-quiet disconnect" onClick={onDisconnect}>
              Disconnect
            </button>
          </div>
        </header>
        <main className="page-content">{children}</main>
        <footer className="app-footer">
          <span>Payment records are operational data.</span>
          <span>Times shown in East Africa Time (EAT)</span>
        </footer>
      </div>
    </div>
  );
}

function ComingSoon({ name }: { name: string }) {
  return (
    <section className="empty-state panel">
      <h1>{name}</h1>
      <p>This screen is planned for a later implementation phase.</p>
      <Link className="button button-secondary" to="/payments">Return to payments</Link>
    </section>
  );
}

export function App() {
  const [theme, setTheme] = useTheme();
  const [token, setToken] = useState<string | null>(null);
  const [isDemo, setIsDemo] = useState(false);
  const [locked, setLocked] = useState(false);
  const api = useMemo(
    () =>
      new HttpPayguardApi(() => token, () => {
        setToken(null);
        setIsDemo(false);
        setLocked(true);
      }),
    [token],
  );

  if (!token) {
    return (
      <LockScreen
        locked={locked}
        onConnect={(value, demo) => {
          setToken(value);
          setIsDemo(demo);
          setLocked(false);
        }}
        setTheme={setTheme}
        theme={theme}
      />
    );
  }

  return (
    <AppContext.Provider value={{ api, isDemo }}>
      <Shell
        isDemo={isDemo}
        onDisconnect={() => {
          setToken(null);
          setIsDemo(false);
          setLocked(false);
        }}
        setTheme={setTheme}
        theme={theme}
      >
        <Routes>
          <Route element={<PaymentsPage />} path="/payments" />
          <Route element={<PaymentDetailPage />} path="/payments/:id" />
          <Route element={<ComingSoon name="Needs review" />} path="/review-queue" />
          <Route element={<ComingSoon name="Reconciliation" />} path="/reconciliation" />
          <Route element={<ComingSoon name="Replay and verify" />} path="/replay" />
          <Route element={<ComingSoon name="System health" />} path="/health" />
          <Route element={<ComingSoon name="Result-code configuration" />} path="/config" />
          <Route element={<Navigate replace to="/payments" />} path="*" />
        </Routes>
      </Shell>
    </AppContext.Provider>
  );
}
