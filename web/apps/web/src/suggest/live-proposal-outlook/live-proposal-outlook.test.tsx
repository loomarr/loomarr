import { getGetProposalOutlookMockHandler, getHouseholdMockHandler } from "@loomarr/api/msw";
import { proposal } from "@loomarr/fixtures";
import { renderUi } from "@loomarr/test-support";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import { expect, it } from "vitest";
import { outlook } from "@/test/fixtures/outlook";
import { server } from "@/test/msw/server";
import { LiveProposalOutlook } from "./live-proposal-outlook";

it("an older response cannot replace the estimate for newer approval edits", async () => {
  let releaseOld = () => {};
  const oldPending = new Promise<void>((resolve) => {
    releaseOld = resolve;
  });
  let oldReturned = false;
  const requests: unknown[] = [];
  server.use(
    getHouseholdMockHandler({ timeZone: "" }),
    getGetProposalOutlookMockHandler(async ({ request }) => {
      const edit = await request.json();
      requests.push(edit);
      if (requests.length === 1) {
        await oldPending;
        oldReturned = true;
        return outlook();
      }
      return outlook({
        state: "waiting",
        missingAcquisitions: 1,
        programs: 0,
        uniqueRuntimeMs: 0,
        firstRepeatMs: null,
      });
    }),
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = renderUi(
    <QueryClientProvider client={client}>
      <LiveProposalOutlook id="p1" proposal={proposal} edit={{}} />
    </QueryClientProvider>,
  );
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(screen.getByRole("status")).toHaveTextContent("Checking this lineup");
  view.rerender(
    <QueryClientProvider client={client}>
      <LiveProposalOutlook id="p1" proposal={proposal} edit={{ drop: ["movie:tmdb:90000949"] }} />
    </QueryClientProvider>,
  );
  await screen.findByText("A schedule estimate will appear as the selected titles are added.");
  releaseOld();
  await waitFor(() => expect(oldReturned).toBe(true));
  await waitFor(() => expect(requests).toEqual([{}, { drop: ["movie:tmdb:90000949"] }]));
  expect(screen.queryByText("About 4 hours before this lineup repeats.")).not.toBeInTheDocument();
  expect(
    screen.getByText("A schedule estimate will appear as the selected titles are added."),
  ).toBeInTheDocument();
  client.clear();
});
