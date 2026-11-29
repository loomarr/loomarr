import type { LocationDTO, SettingEntry } from "@loomarr/api";
import { SettingEntryApply } from "@loomarr/api/models/settingEntryApply";
import type { SettingKey } from "@loomarr/api/models/settingKey";
import { renderUi } from "@loomarr/test-support";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { InstallationLocation } from "./installation-location";

const mocks = vi.hoisted(() => ({
  locations: [] as LocationDTO[],
  search: vi.fn(),
  resolve: vi.fn(),
  suggestion: vi.fn(),
}));

vi.mock(import("@loomarr/api/endpoints/settings"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    useLocationsSearch: ((...args: unknown[]) => {
      mocks.search(...args);
      return {
        data: { status: 200, data: { locations: mocks.locations } },
        error: null,
        isFetching: false,
      };
    }) as unknown as typeof actual.useLocationsSearch,
    useLocationsGet: ((id: string) => {
      const location = mocks.locations.find((candidate) => candidate.place === id);
      return {
        data: location ? { status: 200, data: { location } } : undefined,
        isError: false,
      };
    }) as unknown as typeof actual.useLocationsGet,
    useLocationsResolve: (() => ({
      mutateAsync: mocks.resolve,
      isPending: false,
    })) as unknown as typeof actual.useLocationsResolve,
    locationsSuggestion: mocks.suggestion as unknown as typeof actual.locationsSuggestion,
  };
});

const entry = (key: SettingKey, value = ""): SettingEntry => ({
  key,
  label: key.endsWith("country") ? "Country" : "Local area",
  group: "filler",
  owner: "settings.location",
  kind: "string",
  value,
  provenance: "default",
  apply: SettingEntryApply.live,
  advanced: false,
  doc: "",
  secret: false,
  set: value !== "",
  ...(key === "filler.language"
    ? {
        kind: "enum",
        enum: ["en", "es"],
        enumOptions: [
          { value: "en", label: "en" },
          { value: "es", label: "es" },
        ],
      }
    : {}),
});

const entries = () => [entry("filler.home_country"), entry("filler.home_place")];

describe("InstallationLocation", () => {
  beforeEach(() => {
    mocks.locations = [];
    mocks.search.mockReset();
    mocks.resolve.mockReset();
    mocks.suggestion.mockReset();
    Object.defineProperty(navigator, "geolocation", { configurable: true, value: undefined });
  });

  it("edits country and place through one searchable Location field", async () => {
    mocks.locations = [
      {
        id: "5128581",
        label: "New York City, United States",
        country: "US",
        place: "5128581",
        region: "New York",
      },
    ];
    const onChange = vi.fn();
    renderUi(<InstallationLocation entries={entries()} values={{}} onChange={onChange} />);

    expect(screen.getAllByRole("combobox")).toHaveLength(1);
    expect(screen.queryByRole("textbox", { name: "Country" })).not.toBeInTheDocument();
    await userEvent.type(screen.getByRole("combobox", { name: "Location" }), "New York");
    const option = screen.getByRole("option", { name: "New York City, United States" });
    await waitFor(() => expect(option).not.toHaveAttribute("aria-disabled", "true"));
    expect(option).toHaveTextContent("New York City, United States");
    await userEvent.click(option);

    expect(onChange).toHaveBeenNthCalledWith(1, "filler.home_country", "US");
    expect(onChange).toHaveBeenNthCalledWith(2, "filler.home_place", "5128581");
  });

  it("shows the saved place by its label and edits the station radius beside it", async () => {
    mocks.locations = [
      { id: "5128581", label: "New York City, United States", country: "US", place: "5128581" },
    ];
    const onChange = vi.fn();
    // The radius renders through the registry's SettingField, like every other setting.
    renderUi(
      <InstallationLocation
        entries={[
          entry("filler.home_country", "US"),
          entry("filler.home_place", "5128581"),
          { ...entry("filler.local_radius_km", "100"), label: "Local station radius", kind: "int" },
        ]}
        values={{}}
        onChange={onChange}
      />,
    );

    expect(screen.getByRole("combobox", { name: "Location" })).toHaveValue("New York City, United States");
    const radius = screen.getByLabelText("Local station radius");
    expect(radius).toHaveValue("100");
    await userEvent.type(radius, "5");
    expect(onChange).toHaveBeenCalledWith("filler.local_radius_km", "1005");
  });

  it("chooses the installation language by its friendly name beside Location", async () => {
    const onChange = vi.fn();
    renderUi(
      <InstallationLocation
        entries={[...entries(), entry("filler.language", "en")]}
        values={{}}
        onChange={onChange}
      />,
    );

    const language = screen.getByRole("combobox", { name: "Commercial language" });
    await userEvent.clear(language);
    await userEvent.type(language, "span");
    await userEvent.click(screen.getByRole("option", { name: "Spanish" }));

    expect(onChange).toHaveBeenCalledWith("filler.language", "es");
    expect(language).toHaveValue("Spanish");
  });

  it("waits for a typing pause before searching", async () => {
    renderUi(<InstallationLocation entries={entries()} values={{}} onChange={vi.fn()} />);

    const input = screen.getByRole("combobox", { name: "Location" });
    await userEvent.type(input, "North Greenbush");

    const queriesBeforePause = mocks.search.mock.calls.map((call) => call[0]?.q);
    expect(queriesBeforePause.filter(Boolean)).toEqual([]);

    await waitFor(() => {
      const queriesAfterPause = mocks.search.mock.calls.map((call) => call[0]?.q).filter(Boolean);
      expect(queriesAfterPause).toEqual(["North Greenbush"]);
    });
  });

  it("uses browser coordinates even when the browser language belongs to another country", async () => {
    Object.defineProperty(navigator, "languages", { configurable: true, value: ["en-GB"] });
    Object.defineProperty(navigator, "geolocation", {
      configurable: true,
      value: {
        getCurrentPosition: (success: PositionCallback) =>
          success({ coords: { latitude: 40.7128, longitude: -74.006 } } as GeolocationPosition),
      },
    });
    mocks.resolve.mockResolvedValue({
      status: 200,
      data: {
        location: {
          id: "5128581",
          label: "New York City, United States",
          country: "US",
          place: "5128581",
          source: "device",
        },
      },
    });
    const onChange = vi.fn();
    renderUi(<InstallationLocation entries={entries()} values={{}} onChange={onChange} />);

    await userEvent.click(screen.getByRole("button", { name: "Use my location" }));

    expect(mocks.resolve).toHaveBeenCalledWith({ data: { latitude: 40.7128, longitude: -74.006 } });
    expect(onChange).toHaveBeenCalledWith("filler.home_country", "US");
    expect(onChange).not.toHaveBeenCalledWith("filler.home_country", "GB");
  });

  it("falls back to a trusted proxy or local-IP suggestion when device location is unavailable", async () => {
    mocks.suggestion.mockResolvedValue({
      status: 200,
      data: {
        suggestion: {
          id: "country-CA",
          label: "Canada",
          country: "CA",
          source: "cloudflare",
          approximate: true,
        },
      },
    });
    const onChange = vi.fn();
    renderUi(<InstallationLocation entries={entries()} values={{}} onChange={onChange} />);

    await userEvent.click(screen.getByRole("button", { name: "Use my location" }));

    expect(onChange).toHaveBeenCalledWith("filler.home_country", "CA");
    expect(onChange).toHaveBeenCalledWith("filler.home_place", "");
    expect(screen.getByText(/approximate/i)).toBeInTheDocument();
  });

  it("keeps manual search usable when automatic location cannot find an answer", async () => {
    mocks.suggestion.mockResolvedValue({ status: 200, data: {} });
    renderUi(<InstallationLocation entries={entries()} values={{}} onChange={vi.fn()} />);

    await userEvent.click(screen.getByRole("button", { name: "Use my location" }));

    expect(screen.getByRole("alert")).toHaveTextContent("Search for your city or country instead");
    expect(screen.getByRole("combobox", { name: "Location" })).toBeEnabled();
  });

  it("does not offer to replace environment-pinned geography", () => {
    renderUi(
      <InstallationLocation
        entries={[
          { ...entry("filler.home_country", "US"), provenance: "env", envVar: "FILLER_HOME_COUNTRY" },
          entry("filler.home_place", "5128581"),
        ]}
        values={{}}
        onChange={vi.fn()}
      />,
    );

    expect(screen.getByRole("combobox", { name: "Location" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Use my location" })).toBeDisabled();
  });
});
