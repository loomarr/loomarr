import { uploadChannelWatermark } from "@loomarr/api/endpoints/channels";
import { getUploadChannelWatermarkMockHandler } from "@loomarr/api/msw";
import { describe, expect, it } from "vitest";
import { server } from "@/test/msw/server";

// One character per byte, so a failure diffs as readable text and every byte still counts.
const bytesText = (bytes: Iterable<number>) => String.fromCharCode(...bytes);

// A file a component uploads crosses jsdom's FormData and File into Node's fetch, and MSW reads the
// multipart body undici writes. This pins that body, byte for byte, to the file the component sent,
// so an environment that loses or rewrites the file fails here rather than as a timeout elsewhere.
// The handler reads the raw body: undici's own multipart parser cannot run under jsdom (setup.ts).
describe("an uploaded file reaching an MSW handler", () => {
  it("arrives as one multipart part with its exact bytes, filename and type", async () => {
    const sent = [0x89, 0x50, 0x4e, 0x47, 0x00, 0xff, 0x41, 0x42, 0x43];
    let received: { contentType: string; body: string } | undefined;
    server.use(
      getUploadChannelWatermarkMockHandler(async ({ request }) => {
        received = {
          contentType: request.headers.get("content-type") ?? "",
          body: bytesText(new Uint8Array(await request.arrayBuffer())),
        };
        return { image: "img-1" };
      }),
    );

    await uploadChannelWatermark("ch-1", {
      file: new File([new Uint8Array(sent)], "logo.png", { type: "image/png" }),
    });

    const boundary = /^multipart\/form-data; boundary=(.+)$/.exec(received?.contentType ?? "")?.[1];
    expect(boundary, received?.contentType).toBeDefined();
    expect(received?.body).toBe(
      `--${boundary}\r\n` +
        `Content-Disposition: form-data; name="file"; filename="logo.png"\r\n` +
        "Content-Type: image/png\r\n\r\n" +
        bytesText(sent) +
        `\r\n--${boundary}--\r\n`,
    );
  });
});
