import { useCallback, useMemo, useState } from "react";

export function makeDirtyDialogProps(isDirty: boolean, onClose: () => void) {
  return {
    disableEscapeKeyDown: isDirty,
    onClose: (_event: object, reason: "backdropClick" | "escapeKeyDown") => {
      if (isDirty && (reason === "backdropClick" || reason === "escapeKeyDown")) {
        return;
      }
      onClose();
    },
  };
}

export function useDirtyFormDialog<T>(defaultForm: T) {
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState<T>(defaultForm);
  const [initialSnapshot, setInitialSnapshot] = useState(() => JSON.stringify(defaultForm));

  const openWith = useCallback((nextForm: T) => {
    setForm(nextForm);
    setInitialSnapshot(JSON.stringify(nextForm));
    setOpen(true);
  }, []);

  const close = useCallback(() => {
    setOpen(false);
  }, []);

  const isDirty = useMemo(() => open && JSON.stringify(form) !== initialSnapshot, [open, form, initialSnapshot]);

  const dialogProps = useMemo(
    () => ({
      open,
      ...makeDirtyDialogProps(isDirty, close),
    }),
    [open, isDirty, close],
  );

  return { open, setOpen, form, setForm, openWith, close, isDirty, dialogProps };
}
