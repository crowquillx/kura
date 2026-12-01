import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { type FormEvent, type ReactNode, useState } from "react";
import { api, ApiError, describeError } from "../api/client";
import { qk, setupStatusQuery } from "../api/queries";
import type { User } from "../api/types";
import { Button, Field, Input } from "../ui/primitives";

export function Brand({ className }: { className?: string }) {
  return (
    <span className={`inline-flex items-center gap-2 font-semibold tracking-tight ${className ?? ""}`}>
      <svg width="22" height="22" viewBox="0 0 32 32" aria-hidden="true">
        <rect width="32" height="32" rx="7" className="fill-accent" />
        <path d="M6 14 16 7l10 7v2H6z" className="fill-accent-fg" />
        <path d="M9 18h14v7H9z" className="fill-accent-fg" opacity="0.85" />
        <path d="M14 20h4v5h-4z" className="fill-accent" />
      </svg>
      Kura
    </span>
  );
}

function AuthFrame({ title, lead, children }: { title: string; lead: ReactNode; children: ReactNode }) {
  return (
    <main className="mx-auto flex min-h-dvh w-full max-w-sm flex-col justify-center px-4 py-10">
      <Brand className="mb-8 text-lg" />
      <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
      <p className="mt-2 text-sm text-muted">{lead}</p>
      <div className="mt-6">{children}</div>
    </main>
  );
}

interface Credentials {
  username: string;
  password: string;
}

function signIn(body: Credentials) {
  return api.post<{ user: User }>("/auth/login", { body });
}

export function SetupPage() {
  const client = useQueryClient();
  const navigate = useNavigate();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [again, setAgain] = useState("");
  const [token, setToken] = useState("");
  const mismatch = again !== "" && again !== password;
  // The server asks for its one-time setup token unless this request comes from the machine it runs on.
  const status = useQuery(setupStatusQuery);
  const tokenRequired = status.data?.token_required ?? false;

  const create = useMutation({
    mutationFn: async (body: Credentials) => {
      await api.post("/setup", { body: tokenRequired || token.trim() ? { ...body, setup_token: token.trim() } : body });
      return signIn(body);
    },
    onSuccess: async (r) => {
      client.setQueryData(qk.setup, { needs_setup: false });
      client.setQueryData(qk.me, { user: r.user, auth: "session" });
      await navigate({ to: "/welcome" });
    },
  });
  const fields = create.error instanceof ApiError ? create.error.fields : {};
  const tokenError =
    create.error instanceof ApiError && (create.error.code === "setup_token_required" || create.error.code === "setup_token_invalid")
      ? create.error.message
      : undefined;
  const other = create.error && Object.keys(fields).length === 0 && !tokenError ? describeError(create.error) : null;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (password !== again) return;
    create.mutate({ username: username.trim(), password });
  }

  return (
    <AuthFrame title="Set up Kura" lead="Create the administrator account. This page works only while no account exists.">
      <form onSubmit={submit} className="flex flex-col gap-4" aria-label="Create administrator">
        <Field label="Username" hint="Letters, digits and . _ @ - ; at most 64 characters." error={fields.username}>
          {(a) => (
            <Input {...a} name="username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required pattern="[A-Za-z0-9._@\-]{1,64}" autoCapitalize="none" spellCheck={false} />
          )}
        </Field>
        {tokenRequired || tokenError ? (
          <Field
            label="Setup token"
            hint="Kura printed a one-time token in its log at start-up and wrote it to the setup-token file in its data directory. It is asked for because this browser is not on the machine Kura runs on."
            error={tokenError ?? fields.setup_token}
          >
            {(a) => <Input {...a} name="setup-token" value={token} onChange={(e) => setToken(e.target.value)} autoComplete="off" spellCheck={false} required className="font-mono" />}
          </Field>
        ) : null}
        <Field label="Password" hint="At least 10 characters, and not built from the username." error={fields.password}>
          {(a) => <Input {...a} name="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" required minLength={10} />}
        </Field>
        <Field label="Password again" error={mismatch ? "The passwords differ." : undefined}>
          {(a) => <Input {...a} name="password-again" type="password" value={again} onChange={(e) => setAgain(e.target.value)} autoComplete="new-password" required />}
        </Field>
        {other ? (
          <p role="alert" className="text-sm text-danger">
            {other}
          </p>
        ) : null}
        <Button type="submit" variant="primary" busy={create.isPending} disabled={mismatch}>
          Create account
        </Button>
      </form>
    </AuthFrame>
  );
}

export function LoginPage() {
  const client = useQueryClient();
  const navigate = useNavigate();
  const { next } = useSearch({ from: "/login" });
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");

  const login = useMutation({
    mutationFn: signIn,
    onSuccess: async (r) => {
      client.setQueryData(qk.me, { user: r.user, auth: "session" });
      if (next) await navigate({ href: next });
      else await navigate({ to: "/" });
    },
  });
  const err = login.error;
  let message: string | null = null;
  if (err instanceof ApiError && err.code === "rate_limited") {
    message = `Too many attempts. Try again${err.retryAfter ? ` in ${Math.ceil(err.retryAfter / 60)} min` : " later"}.`;
  } else if (err instanceof ApiError && err.code === "invalid_credentials") {
    message = "That username and password do not match.";
  } else if (err) {
    message = describeError(err);
  }

  function submit(e: FormEvent) {
    e.preventDefault();
    login.mutate({ username: username.trim(), password });
  }

  return (
    <AuthFrame title="Sign in" lead="Kura keeps you signed in on this browser with a session cookie.">
      <form onSubmit={submit} className="flex flex-col gap-4" aria-label="Sign in">
        <Field label="Username">
          {(a) => <Input {...a} name="username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" required autoCapitalize="none" spellCheck={false} />}
        </Field>
        <Field label="Password">
          {(a) => <Input {...a} name="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required />}
        </Field>
        {message ? (
          <p role="alert" className="text-sm text-danger">
            {message}
          </p>
        ) : null}
        <Button type="submit" variant="primary" busy={login.isPending}>
          Sign in
        </Button>
      </form>
    </AuthFrame>
  );
}
