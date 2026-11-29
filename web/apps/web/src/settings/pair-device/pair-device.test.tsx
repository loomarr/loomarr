import { getDevicePairApproveMockHandler } from "@loomarr/api/msw";
import { renderUi } from "@loomarr/test-support";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { server } from "@/test/msw/server";
import { PairDevice } from "./pair-device";

const makeWrapper = () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
};

const signedIn = () =>
  server.use(
    http.get("*/v1/auth/me", () =>
      HttpResponse.json({ id: "u-kid", name: "kid", role: "member", disabled: false }),
    ),
  );

const signedOut = () =>
  server.use(http.get("*/v1/auth/me", () => HttpResponse.json({ title: "Unauthorized" }, { status: 401 })));

describe("PairDevice", () => {
  it("prefills the code from the URL without approving it", async () => {
    signedIn();
    let approvals = 0;
    server.use(
      http.post("*/v1/auth/device/approve", () => {
        approvals += 1;
        return HttpResponse.json({ deviceName: "Shield" });
      }),
    );
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    const field = await screen.findByLabelText("Code shown on the device");
    expect(field).toHaveValue("BCDF-GHJK");
    // ⚠ The consent property: arriving with ?code= must NEVER approve on its own, or any link a
    // person opens could pair a device silently.
    expect(approvals).toBe(0);
  });

  // ADR 0043: a paired device acts with its approver's real role, so an admin's device is an admin.
  it("says the device acts with your access and role", async () => {
    signedIn();
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    expect(await screen.findByText(/The device acts with your access and role\./)).toBeInTheDocument();
    expect(screen.queryByText(/member access/)).not.toBeInTheDocument();
  });

  it("approves on an explicit click and names the device", async () => {
    signedIn();
    server.use(getDevicePairApproveMockHandler({ deviceName: "Living Room Shield" }));
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    await userEvent.click(await screen.findByRole("button", { name: "Add device" }));

    expect(await screen.findByText(/Living Room Shield is ready/)).toBeInTheDocument();
  });

  it("explains a rejected code rather than failing silently", async () => {
    signedIn();
    server.use(
      http.post("*/v1/auth/device/approve", () =>
        HttpResponse.json({ title: "Code not found" }, { status: 404 }),
      ),
    );
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    await userEvent.click(await screen.findByRole("button", { name: "Add device" }));

    // The identical message for a wrong code AND an expired one is the deliberate guess-guard
    // in handleDeviceApprove (internal/api/deviceroutes.go) — never split, or the message
    // itself becomes an oracle for grinding codes.
    expect(await screen.findByText(/wrong or has expired/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
  });

  // Maintainer decision (#1817, pairing states): the rate limiter gets its own message rather
  // than the "wrong or expired" copy, which would tell someone to recheck a code that was never
  // wrong.
  it("names a rate limit instead of blaming the code", async () => {
    signedIn();
    server.use(
      http.post("*/v1/auth/device/approve", () =>
        HttpResponse.json({ title: "Too many attempts" }, { status: 429 }),
      ),
    );
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    await userEvent.click(await screen.findByRole("button", { name: "Add device" }));

    expect(
      await screen.findByText("Too many pairing codes tried. Wait a moment and try again."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/wrong or has expired/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
  });

  // Maintainer decision (#1817, pairing states): a 5xx or a dropped request is worth retrying
  // with the same code — unlike a bad or expired one, nothing about the code was the problem.
  it("offers to retry a 5xx with the same code, rather than blaming it", async () => {
    signedIn();
    let approvals = 0;
    server.use(
      http.post("*/v1/auth/device/approve", () => {
        approvals += 1;
        if (approvals === 1) return HttpResponse.json({ title: "Internal error" }, { status: 500 });
        return HttpResponse.json({ deviceName: "Shield" });
      }),
    );
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    await userEvent.click(await screen.findByRole("button", { name: "Add device" }));

    expect(
      await screen.findByText("Couldn't reach Loomarr. Check your connection and try again."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/wrong or has expired/)).not.toBeInTheDocument();

    await userEvent.click(await screen.findByRole("button", { name: "Try again" }));

    expect(await screen.findByText(/Shield is ready/)).toBeInTheDocument();
    expect(approvals).toBe(2);
  });

  it("offers to retry a network failure with the same code", async () => {
    signedIn();
    server.use(http.post("*/v1/auth/device/approve", () => HttpResponse.error()));
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    await userEvent.click(await screen.findByRole("button", { name: "Add device" }));

    expect(
      await screen.findByText("Couldn't reach Loomarr. Check your connection and try again."),
    ).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Try again" })).toBeInTheDocument();
  });

  // Signed-out is an expected arrival, not an error: the person holding the remote often is not
  // signed in on the phone they are typing on.
  // An app's OAuth sign-in: approving hands the browser to the server step that finishes it, and the
  // page says an app (not a TV) is asking.
  it("continues an app's sign-in after approval instead of confirming", async () => {
    signedIn();
    server.use(getDevicePairApproveMockHandler({ deviceName: "Claude (claude.ai)" }));
    const assign = vi.fn();
    vi.spyOn(window, "location", "get").mockReturnValue({ ...window.location, assign });
    let asked = "";
    server.use(
      http.get("*/v1/oauth/request", ({ request }) => {
        asked = new URL(request.url).searchParams.get("request") ?? "";
        return HttpResponse.json({ app: "Claude", sendsTo: "claude.ai", loopback: false });
      }),
    );
    const next = "/v1/oauth/continue?request=Zb3k_Q9-xY2mN4pL7vR1sT6uW8aC0dEf";
    renderUi(<PairDevice initialCode="BCDF-GHJK" next={next} />, { wrapper: makeWrapper() });

    expect(await screen.findByText("Claude wants to sign in to Loomarr as you.")).toBeInTheDocument();
    expect(screen.getByText(/It sends the sign-in to claude\.ai\./)).toBeInTheDocument();
    expect(asked).toBe("Zb3k_Q9-xY2mN4pL7vR1sT6uW8aC0dEf");
    await userEvent.click(screen.getByRole("button", { name: "Add device" }));

    await vi.waitFor(() => expect(assign).toHaveBeenCalledWith(next));
    expect(screen.queryByText(/is ready/)).not.toBeInTheDocument();
    vi.restoreAllMocks();
  });

  // Approving a sign-in the page could not describe would be consent to an unknown app.
  it("will not approve an app's sign-in it cannot describe", async () => {
    signedIn();
    server.use(
      http.get("*/v1/oauth/request", () =>
        HttpResponse.json({ title: "Sign-in expired", status: 404 }, { status: 404 }),
      ),
    );
    const next = "/v1/oauth/continue?request=Zb3k_Q9-xY2mN4pL7vR1sT6uW8aC0dEf";
    renderUi(<PairDevice initialCode="BCDF-GHJK" next={next} />, { wrapper: makeWrapper() });

    expect(await screen.findByText(/This sign-in has expired or was already finished/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add device" })).toBeDisabled();
  });

  it("keeps an app's sign-in in the return link when signed out", async () => {
    signedOut();
    const next = "/v1/oauth/continue?request=Zb3k_Q9-xY2mN4pL7vR1sT6uW8aC0dEf";
    renderUi(<PairDevice initialCode="BCDF-GHJK" next={next} />, { wrapper: makeWrapper() });

    const link = await screen.findByRole("link", { name: "Sign in" });
    const href = new URL(link.getAttribute("href") ?? "", "http://x");
    const back = new URL(href.searchParams.get("redirect") ?? "", "http://x");
    expect(back.searchParams.get("next")).toBe(next);
  });

  it("offers sign-in and keeps the code in the return link", async () => {
    signedOut();
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    const link = await screen.findByRole("link", { name: "Sign in" });
    expect(link).toHaveAttribute("href", expect.stringContaining("%2Fpair%3Fcode%3DBCDF-GHJK"));
    expect(screen.getByText("BCDF-GHJK")).toBeInTheDocument();
  });

  it("does not submit an empty code", async () => {
    signedIn();
    renderUi(<PairDevice />, { wrapper: makeWrapper() });

    expect(await screen.findByRole("button", { name: "Add device" })).toBeDisabled();
  });

  it("blocks a blank code even when the form is submitted directly", async () => {
    signedIn();
    let approvals = 0;
    server.use(
      http.post("*/v1/auth/device/approve", () => {
        approvals += 1;
        return HttpResponse.json({ deviceName: "Shield" });
      }),
    );
    renderUi(<PairDevice />, { wrapper: makeWrapper() });

    const field = await screen.findByLabelText("Code shown on the device");
    await userEvent.type(field, "   ");
    const form = field.closest("form");
    if (!form) throw new Error("the code field is not in a form");
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      fireEvent.submit(form);
      await act(() => vi.advanceTimersByTimeAsync(1_000));
      expect(approvals).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps a rejected code for correction and clears an approved one", async () => {
    signedIn();
    let approvals = 0;
    server.use(
      http.post("*/v1/auth/device/approve", () => {
        approvals += 1;
        if (approvals === 1) return HttpResponse.json({ title: "Code not found" }, { status: 404 });
        return HttpResponse.json({ deviceName: "Shield" });
      }),
    );
    renderUi(<PairDevice initialCode="BCDF-GHJK" />, { wrapper: makeWrapper() });

    const field = await screen.findByLabelText("Code shown on the device");
    await userEvent.click(screen.getByRole("button", { name: "Add device" }));
    expect(await screen.findByText(/wrong or has expired/)).toBeInTheDocument();
    expect(field).toHaveValue("BCDF-GHJK");

    await userEvent.click(screen.getByRole("button", { name: "Add device" }));
    expect(await screen.findByText(/Shield is ready/)).toBeInTheDocument();
    expect(field).toHaveValue("");
  });
});
