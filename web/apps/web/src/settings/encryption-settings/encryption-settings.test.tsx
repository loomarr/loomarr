import {
  getSystemEncryptionRotateDataKeyMockHandler,
  getSystemEncryptionStatusMockHandler,
} from "@loomarr/api/msw";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { server } from "@/test/msw/server";
import { EncryptionSettings } from "./encryption-settings";

describe("EncryptionSettings", () => {
  it("shows the non-secret fingerprint and rotates the data key", async () => {
    let rotations = 0;
    server.use(
      getSystemEncryptionStatusMockHandler({
        enabled: true,
        installationKeyFingerprint: "sha256:0123456789abcdef",
        dataKeyCount: 1,
      }),
      getSystemEncryptionRotateDataKeyMockHandler(() => {
        rotations += 1;
      }),
    );
    renderUi(<EncryptionSettings />);

    expect(await screen.findByText("sha256:0123456789abcdef")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Rotate data key" }));
    // The first press only asks: rotation can't be taken back.
    expect(screen.getByText(/This can't be undone/)).toBeInTheDocument();
    expect(rotations).toBe(0);
    await userEvent.click(screen.getByRole("button", { name: "Rotate data key" }));

    expect(await screen.findByText(/Stored settings were re-encrypted/)).toBeInTheDocument();
    expect(rotations).toBe(1);
  });

  it("rotates nothing when the operator backs out", async () => {
    let rotations = 0;
    server.use(
      getSystemEncryptionStatusMockHandler({
        enabled: true,
        installationKeyFingerprint: "sha256:0123456789abcdef",
        dataKeyCount: 1,
      }),
      getSystemEncryptionRotateDataKeyMockHandler(() => {
        rotations += 1;
      }),
    );
    renderUi(<EncryptionSettings />);

    await screen.findByText("sha256:0123456789abcdef");
    await userEvent.click(screen.getByRole("button", { name: "Rotate data key" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(screen.queryByText(/This can't be undone/)).not.toBeInTheDocument();
    expect(rotations).toBe(0);
  });
});
