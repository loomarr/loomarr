import { renderUi } from "@loomarr/test-support";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { IntentForm } from "./intent-form";

// The form's own comment claims the constraints "now actually reach the server". That
// was true of the four it rendered and silently untrue of mustInclude/mustExclude,
// which the shared schema declared and the scorer consumed (score.go weights a
// must-include match) with no way to set them short of hand-crafting an API call.
//
// These assert on the SUBMITTED INTENT rather than on the inputs, because the defect
// was never that a field looked wrong — it was that a field never travelled.

const openConstraints = () => fireEvent.click(screen.getByRole("button", { name: /add details/i }));

describe("IntentForm", () => {
  it("submits a description on its own", async () => {
    const onSubmit = vi.fn();
    renderUi(<IntentForm onSubmit={onSubmit} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "90s action movies" } });
    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ description: "90s action movies" })),
    );
  });

  it("explains a blank or invalid description without submitting a job", async () => {
    const onSubmit = vi.fn();
    renderUi(<IntentForm onSubmit={onSubmit} />);

    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Describe the channel you want");
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("takes the explanation away once the description changes", async () => {
    renderUi(<IntentForm onSubmit={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));
    await screen.findByRole("alert");

    fireEvent.change(screen.getByRole("textbox"), { target: { value: "90s action movies" } });

    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
  });

  it("restores every failed-request constraint for an authorized edit", async () => {
    const onSubmit = vi.fn();
    renderUi(
      <IntentForm
        initialIntent={{
          description: "90s action movies",
          era: "1990s",
          tone: "high-energy",
          runtimeTargetMin: 180,
          maxAcquisitions: 10,
          mustInclude: ["The Velvet Cartographer"],
          mustExclude: ["Clowns"],
        }}
        onSubmit={onSubmit}
      />,
    );

    // The details the failed request carried are already open (#2746): nothing to expand.
    expect(screen.getByRole("button", { name: /hide details/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));

    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({
          era: "1990s",
          tone: "high-energy",
          runtimeTargetMin: 180,
          maxAcquisitions: 10,
          mustInclude: ["The Velvet Cartographer"],
          mustExclude: ["Clowns"],
        }),
      ),
    );
  });

  it("starts with the details closed when the request carried none", () => {
    renderUi(<IntentForm initialIntent={{ description: "90s action movies" }} onSubmit={vi.fn()} />);

    expect(screen.getByRole("button", { name: /add details/i })).toBeInTheDocument();
    expect(screen.queryByLabelText(/must include/i)).not.toBeInTheDocument();
  });

  it("carries mustInclude and mustExclude to the server", async () => {
    const onSubmit = vi.fn();
    renderUi(<IntentForm onSubmit={onSubmit} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "90s action movies" } });
    openConstraints();
    fireEvent.change(screen.getByLabelText(/must include/i), {
      target: { value: "The Seventh Satellite Choir, The Velvet Cartographer" },
    });
    fireEvent.change(screen.getByLabelText(/must exclude/i), { target: { value: "Pelican Point Motel" } });
    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));

    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({
          mustInclude: ["The Seventh Satellite Choir", "The Velvet Cartographer"],
          mustExclude: ["Pelican Point Motel"],
        }),
      ),
    );
  });

  it("omits the term lists entirely when left blank", async () => {
    // Absence, not []. An empty array is a claim ("nothing is required"); omitting the
    // field is the truth ("the user didn't say"), and omitempty drops it on the wire.
    const onSubmit = vi.fn();
    renderUi(<IntentForm onSubmit={onSubmit} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "90s action movies" } });
    openConstraints();
    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));

    // Asserted via objectContaining rather than indexing mock.calls: under
    // noUncheckedIndexedAccess `calls[0]` is possibly-undefined, and this says the
    // same thing without a non-null assertion.
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({ mustInclude: undefined, mustExclude: undefined }),
      ),
    );
  });

  it("ignores stray separators rather than sending empty terms", async () => {
    const onSubmit = vi.fn();
    renderUi(<IntentForm onSubmit={onSubmit} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "90s action movies" } });
    openConstraints();
    fireEvent.change(screen.getByLabelText(/must include/i), {
      target: { value: " The Velvet Cartographer , , ,Marigold Protocol " },
    });
    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));

    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({ mustInclude: ["The Velvet Cartographer", "Marigold Protocol"] }),
      ),
    );
  });

  it("still carries the four original constraints", async () => {
    // Guard against the new fields displacing what already worked.
    const onSubmit = vi.fn();
    renderUi(<IntentForm onSubmit={onSubmit} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "90s action movies" } });
    openConstraints();
    fireEvent.change(screen.getByLabelText(/^era$/i), { target: { value: "1990s" } });
    fireEvent.change(screen.getByLabelText(/^tone$/i), { target: { value: "high-energy" } });
    fireEvent.change(screen.getByLabelText(/target length/i), { target: { value: "180" } });
    fireEvent.change(screen.getByLabelText(/maximum new titles/i), { target: { value: "10" } });
    fireEvent.click(screen.getByRole("button", { name: /suggest/i }));

    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({
          era: "1990s",
          tone: "high-energy",
          runtimeTargetMin: 180,
          maxAcquisitions: 10,
        }),
      ),
    );
  });
});
