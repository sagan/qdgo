import { Chip, DialogTitle } from "@mui/material";
import type { ReactNode } from "react";

interface DirtyDialogTitleProps {
  isDirty: boolean;
  children: ReactNode;
}

/**
 * DialogTitle that displays a "dirty" chip in the top-right corner when the form has unsaved changes.
 */
export default function DirtyDialogTitle({ isDirty, children }: DirtyDialogTitleProps) {
  return (
    <DialogTitle
      sx={{
        display: "flex",
        alignItems: "center",
        justifyContent: "space-between",
        gap: 1,
      }}
    >
      <span>{children}</span>
      {isDirty && <Chip size="small" color="warning" variant="outlined" label="dirty" />}
    </DialogTitle>
  );
}
