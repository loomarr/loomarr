import type { ComponentProps } from "react";
import { TunerLoader } from "@/components/loomarr/shell/tuner-loader";

type TuningOverlayProps = ComponentProps<typeof TunerLoader> & {
  /** The tuned channel's still, decoded on demand for a cold channel. */
  stillURL?: string;
};

// The tuner's "acquiring signal" overlay covers the warm-up beat (cold encoder, first segment not cut
// yet) so the viewer sees a channel tuning in, not a black frame. Under it, the tuned channel's still
// replaces the previous channel's held frame, so the picture already belongs to the channel being
// tuned. The loader's wash covers both (#1620): it drains a held frame on a switch, and a still that
// lands later arrives already under the snow, so the readout never sits on a picture.
const TuningOverlay = ({ stillURL, ...loader }: TuningOverlayProps) => (
  <>
    {stillURL && (
      <img
        src={stillURL}
        alt=""
        style={{
          height: "100%",
          inset: 0,
          objectFit: "contain",
          position: "absolute",
          width: "100%",
        }}
      />
    )}
    <TunerLoader {...loader} />
  </>
);

export type { TuningOverlayProps };
export { TuningOverlay };
