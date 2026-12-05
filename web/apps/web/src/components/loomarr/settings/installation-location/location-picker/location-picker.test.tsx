import { getLocationsSearchMockHandler } from "@loomarr/api/msw";
import { createTestQueryClient, renderUi } from "@loomarr/test-support";
import { QueryClientProvider } from "@tanstack/react-query";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { server } from "@/test/msw/server";
import { LocationPicker } from "./location-picker";

it("chooses one server-resolved location from the typeahead", async () => {
  const onChange = vi.fn();
  server.use(
    getLocationsSearchMockHandler({
      locations: [
        {
          id: "5129061",
          label: "North Greenbush, United States",
          country: "US",
          place: "5129061",
          city: "North Greenbush",
          region: "New York",
        },
      ],
    }),
  );

  renderUi(<LocationPicker value={{ country: "" }} onChange={onChange} />, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={createTestQueryClient()}>{children}</QueryClientProvider>
    ),
  });
  await userEvent.type(screen.getByRole("combobox", { name: "Location" }), "North Greenbush");
  const option = await screen.findByRole("option", { name: /^North Greenbush/ });
  // The city leads, and the region and country tell same-named cities apart.
  expect(option).toHaveTextContent("North Greenbush");
  expect(option).toHaveTextContent("New York, United States");
  await userEvent.click(option);

  expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ country: "US", place: "5129061" }));
});
