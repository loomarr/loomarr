import { people } from "@loomarr/fixtures";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { PeopleRoster } from "./people-roster";

describe("PeopleRoster", () => {
  it("keeps identity and account state scannable and selects a person", async () => {
    const onSelect = vi.fn();
    renderUi(
      <PeopleRoster
        users={[people.localAdmin, people.importedMember]}
        selfId={people.localAdmin.id}
        onSelect={onSelect}
      />,
    );
    expect(screen.getByText("Local account")).toBeInTheDocument();
    expect(screen.getByText(/Media-server account/)).toBeInTheDocument();
    expect(screen.getByText("You")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Manage Greta Finch/ }));
    expect(onSelect).toHaveBeenCalledWith(people.importedMember);
  });

  it("says the request count is a quota (#2751)", () => {
    renderUi(<PeopleRoster users={[people.importedMember]} onSelect={() => {}} />);
    expect(screen.getByText(/^Request quota \d+ \/ \d+$/)).toBeInTheDocument();
    expect(screen.queryByText(/^Requests\b/)).not.toBeInTheDocument();
  });

  it("shows when each person was last seen, and Never for someone who hasn't signed in", () => {
    const now = Date.parse("2026-07-19T12:00:00Z");
    renderUi(
      <PeopleRoster
        users={[{ ...people.importedMember, lastSeenAt: now - 2 * 3_600_000 }, people.disabled]}
        onSelect={() => {}}
        now={now}
      />,
    );
    const row = (name: string) => screen.getByText(name).closest('[role="listitem"]') as HTMLElement;
    expect(row("Greta Finch")).toHaveTextContent("seen 2h ago");
    expect(row("Alder Wren")).toHaveTextContent("Never seen");
  });

  it("searches and filters the loaded roster with an explicit no-results state", async () => {
    renderUi(<PeopleRoster users={Object.values(people)} onSelect={() => {}} />);
    await userEvent.type(screen.getByLabelText("Search people"), "Greta");
    expect(screen.getByRole("button", { name: /^Manage Greta Finch/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Manage Adela Hale/ })).not.toBeInTheDocument();

    await userEvent.clear(screen.getByLabelText("Search people"));
    await userEvent.type(screen.getByLabelText("Search people"), "Nobody");
    expect(screen.getByText("No matching people")).toBeInTheDocument();
  });

  it("points an empty roster to the page-header actions", () => {
    renderUi(<PeopleRoster users={[]} onSelect={() => {}} />);
    expect(screen.getByText(/use the actions above/i)).toBeInTheDocument();
    expect(screen.queryByText(/create a local account below/i)).not.toBeInTheDocument();
  });
});
