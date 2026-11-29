import { LoomarrProvider } from "@loomarr/design-system";
import { renderUi } from "@loomarr/test-support";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ApprovalQueueItem } from "./approval-queue-item";

describe("ApprovalQueueItem", () => {
  it("approves in one click; deny arms a reason first", async () => {
    const onApprove = vi.fn();
    const onDeny = vi.fn();
    renderUi(<ApprovalQueueItem title="90s Action" acquisitions={3} onApprove={onApprove} onDeny={onDeny} />);
    expect(screen.getByText("3 to acquire")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /approve/i }));
    expect(onApprove).toHaveBeenCalledOnce();

    // Deny is deliberately two-step: approving needs no explanation, declining does.
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    expect(onDeny).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    await waitFor(() => expect(onDeny).toHaveBeenCalledOnce());
  });

  it("sends the typed reason to onDeny", async () => {
    // A1: the API has persisted `denyReason` and this component has rendered it since
    // day one, but every call site sent `{}` — so the field was always empty and a
    // member never learned why. This is the missing capture half.
    const onDeny = vi.fn();
    renderUi(<ApprovalQueueItem title="X" onDeny={onDeny} />);
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    fireEvent.change(screen.getByLabelText(/why not/i), {
      target: { value: "Over the cap this week." },
    });
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    await waitFor(() => expect(onDeny).toHaveBeenCalledWith("Over the cap this week."));
  });

  it("denies when Enter is pressed in the reason", async () => {
    const onDeny = vi.fn();
    renderUi(<ApprovalQueueItem title="X" onDeny={onDeny} />);
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    await userEvent.type(screen.getByLabelText(/why not/i), "  Ask Monday  {Enter}");
    await waitFor(() => expect(onDeny).toHaveBeenCalledWith("Ask Monday"));
  });

  it("sends undefined rather than an empty string when no reason is typed", async () => {
    // The reason is optional by design — requiring one would make declining a chore.
    // But "" must not reach the API as a reason: omitempty drops it, and a blank
    // string would render as an empty explanation rather than none at all.
    const onDeny = vi.fn();
    renderUi(<ApprovalQueueItem title="X" onDeny={onDeny} />);
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    await waitFor(() => expect(onDeny).toHaveBeenCalledWith(undefined));
  });

  it("cancel abandons the deny without calling onDeny", () => {
    const onDeny = vi.fn();
    renderUi(<ApprovalQueueItem title="X" onDeny={onDeny} />);
    fireEvent.click(screen.getByRole("button", { name: /deny/i }));
    fireEvent.click(screen.getByRole("button", { name: /cancel/i }));
    expect(onDeny).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: /approve/i })).toBeInTheDocument();
  });

  it("disables actions while approving", () => {
    renderUi(<ApprovalQueueItem title="X" status="approving" />);
    expect(screen.getByRole("button", { name: /approve/i })).toBeDisabled();
  });

  it("shows the deny reason and retires the actions when denied", () => {
    renderUi(<ApprovalQueueItem title="X" status="denied" denyReason="Over the acquisition cap." />);
    expect(screen.getByText("Over the acquisition cap.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /approve/i })).not.toBeInTheDocument();
  });

  // --- §4 PROPOSAL HONESTY (#259) -------------------------------------------------------------

  // A refusal changes what the Approve button MEANS, so it renders on the card itself rather than
  // behind the "Show picks" toggle. Before this, an admin approved seven titles, got five, and
  // nothing on the card said which two or why.
  it("names refused titles and their rating WITHOUT expanding the picks toggle", () => {
    renderUi(
      <ApprovalQueueItem
        title="90s Saturday morning cartoons"
        lineup={[
          {
            mediaType: "movie",
            name: "Sunny Toons",
            tmdbId: 90005001,
            officialRating: "TV-Y7",
            inLibrary: true,
          },
        ]}
        refused={[
          {
            item: {
              mediaType: "movie",
              name: "Midnight Toons",
              tmdbId: 90005004,
              officialRating: "TV-MA",
              inLibrary: true,
            },
            reason: "over_ceiling",
          },
        ]}
        audienceLimit="TV-Y7"
      />,
    );

    // ⚠ No click first. The whole point is that this is visible before any interaction.
    expect(screen.getByText(/1 title was left out/i)).toBeInTheDocument();
    expect(screen.getByText("Midnight Toons")).toBeInTheDocument();
    expect(screen.getByText(/rated TV-MA/i)).toBeInTheDocument();
    // Why, and how to change it, in plain words naming the limit.
    expect(
      screen.getByText(/audience limit is TV-Y7, so anything rated higher is left out/i),
    ).toBeInTheDocument();
    expect(screen.getByText(/raise the audience limit after the channel is created/i)).toBeInTheDocument();
    // The picks list is still collapsed, so the refusal is not merely leaking out of it.
    expect(screen.queryByText("Sunny Toons")).not.toBeInTheDocument();
  });

  // #3012: one button names the lowest limit that lets them in; it rides the approval as an edit.
  describe("Raise to <rating>", () => {
    const refused = [
      {
        item: {
          mediaType: "movie" as const,
          name: "Midnight Toons",
          officialRating: "TV-G",
          inLibrary: true,
        },
        reason: "over_ceiling",
      },
    ];

    it("sets the edit's audience, keeps the title edits, and takes it back on a second press", () => {
      const onEdit = vi.fn();
      const { rerender } = renderUi(
        <ApprovalQueueItem
          title="Toons"
          refused={refused}
          audienceLimit="TV-Y7"
          raiseAudienceTo="TV-G"
          edit={{ note: "Bigger kids too" }}
          onEdit={onEdit}
        />,
      );
      const raise = screen.getByRole("button", { name: "Raise to TV-G" });
      expect(raise).toHaveAttribute("aria-pressed", "false");
      expect(screen.queryByText(/after the channel is created/i)).not.toBeInTheDocument();
      fireEvent.click(raise);
      expect(onEdit).toHaveBeenLastCalledWith({ note: "Bigger kids too", audience: "TV-G" });

      rerender(
        <ApprovalQueueItem
          title="Toons"
          refused={refused}
          audienceLimit="TV-Y7"
          raiseAudienceTo="TV-G"
          edit={{ audience: "TV-G" }}
          onEdit={onEdit}
        />,
      );
      expect(screen.getByRole("button", { name: "Raise to TV-G" })).toHaveAttribute("aria-pressed", "true");
      expect(screen.getByText(/Approving raises this channel's audience limit to TV-G/i)).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Raise to TV-G" }));
      expect(onEdit).toHaveBeenLastCalledWith(undefined);
    });

    it("offers no button where the card can't edit", () => {
      renderUi(
        <ApprovalQueueItem title="Toons" refused={refused} audienceLimit="TV-Y7" raiseAudienceTo="TV-G" />,
      );
      expect(screen.queryByRole("button", { name: /raise to/i })).not.toBeInTheDocument();
      expect(screen.getByText(/raise the audience limit after the channel is created/i)).toBeInTheDocument();
    });
  });

  // Nothing refused ⇒ nothing rendered. A permanent "0 titles won't be included" would train an
  // admin to skip the notice on exactly the rows where it matters.
  it("renders no refusal notice when nothing was refused", () => {
    renderUi(<ApprovalQueueItem title="80s action heroes" refused={[]} />);
    expect(screen.queryByText(/left out/i)).not.toBeInTheDocument();
  });

  it("still explains the refusal when the proposal carries no limit to name", () => {
    renderUi(
      <ApprovalQueueItem
        title="X"
        refused={[
          { item: { mediaType: "movie", name: "Midnight Toons", inLibrary: true }, reason: "over_ceiling" },
        ]}
      />,
    );
    expect(screen.getByText(/rated unknown/i)).toBeInTheDocument();
    expect(
      screen.getByText(/This channel has an audience limit, so anything rated higher/i),
    ).toBeInTheDocument();
  });

  // #2030 decision 38: a holiday the household's country doesn't keep never comes into season, so
  // the card says the channel won't follow it rather than letting an admin expect a seasonal one.
  it("says which holidays the household's country doesn't keep", () => {
    renderUi(
      <LoomarrProvider theme="dark">
        <ApprovalQueueItem
          title="A Thanksgiving movie channel"
          seasonNotKept={{ country: "GB", holidays: ["Thanksgiving"] }}
        />
      </LoomarrProvider>,
    );
    expect(
      screen.getByText(
        "Thanksgiving isn't on your holiday calendar (United Kingdom), so this channel won't follow its season.",
      ),
    ).toBeInTheDocument();
  });

  it("names every holiday left out, and none when all are kept", () => {
    const { rerender } = renderUi(
      <LoomarrProvider theme="dark">
        <ApprovalQueueItem
          title="X"
          seasonNotKept={{ country: "CA", holidays: ["Independence Day", "Memorial Day"] }}
        />
      </LoomarrProvider>,
    );
    expect(
      screen.getByText(
        "Independence Day and Memorial Day aren't on your holiday calendar (Canada), so this channel won't follow their seasons.",
      ),
    ).toBeInTheDocument();
    rerender(
      <LoomarrProvider theme="dark">
        <ApprovalQueueItem title="X" />
      </LoomarrProvider>,
    );
    expect(screen.queryByText(/holiday calendar/)).not.toBeInTheDocument();
  });

  it("mounts the feature-owned feedback control separately from approval", () => {
    const renderFeedback = vi.fn((item: { name: string }) => (
      <button type="button">Taste: {item.name}</button>
    ));
    renderUi(
      <ApprovalQueueItem
        title="Classic Kettle Kids"
        lineup={[{ mediaType: "series", name: "Kettle Kids", tmdbId: 90000456, inLibrary: true }]}
        renderFeedback={renderFeedback}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: /show picks/i }));
    expect(screen.getByRole("button", { name: "Taste: Kettle Kids" })).toBeInTheDocument();
    expect(renderFeedback).toHaveBeenCalledWith(expect.objectContaining({ tmdbId: 90000456 }));
  });

  it("explains complete and specific episode modes in the mounted edit surface", () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderUi(
      <QueryClientProvider client={client}>
        <ApprovalQueueItem
          title="Episode collections"
          lineup={[
            {
              mediaType: "series",
              name: "Complete Series",
              tmdbId: 90000001,
              inLibrary: true,
              episodeSelection: { mode: "complete" },
            },
            { mediaType: "series", name: "Legacy Series", tmdbId: 90000002, inLibrary: true },
            {
              mediaType: "series",
              name: "Christmas Series",
              tmdbId: 90000003,
              inLibrary: true,
              episodeSelection: { mode: "holiday", holidays: ["christmas"] },
            },
            {
              mediaType: "series",
              name: "Holiday Series",
              tmdbId: 90000004,
              inLibrary: true,
              episodeSelection: { mode: "holiday" },
            },
          ]}
          onEdit={vi.fn()}
        />
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /review & edit picks/i }));
    expect(screen.getAllByText("All episodes")).toHaveLength(2);
    expect(screen.getByText("christmas episodes")).toBeInTheDocument();
    expect(screen.getByText("Holiday episodes")).toBeInTheDocument();
  });
});
