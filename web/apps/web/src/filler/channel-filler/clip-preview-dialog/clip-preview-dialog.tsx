import {
  Card,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  Stack,
} from "@loomarr/design-system";
import { ClipPreview } from "@/components/loomarr/filler/clip-preview";
import type { ClipPreviewDialogProps } from "./clip-preview-dialog.type";

const ClipPreviewDialog = ({ clip, onClose }: ClipPreviewDialogProps) => (
  <Dialog open={Boolean(clip)} onOpenChange={(open) => !open && onClose()}>
    {clip?.hash ? (
      <DialogContent placement="side">
        <DialogHeader>
          <DialogTitle>{clip.name}</DialogTitle>
          <DialogDescription>Preview from this assembled break</DialogDescription>
        </DialogHeader>
        <Stack padding={24}>
          <Card overflow="hidden">
            <ClipPreview clip={{ hash: clip.hash, name: clip.name }} />
          </Card>
        </Stack>
      </DialogContent>
    ) : null}
  </Dialog>
);

export { ClipPreviewDialog };
