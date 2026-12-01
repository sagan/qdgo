import { type TextFieldProps, IconButton, InputAdornment, TextField } from "@mui/material";
import ContentCopyIcon from "@mui/icons-material/ContentCopy";

export default function TextFieldWithCopy({
  value,
  copyDisabled,
  slotProps,
  ...restProps
}: TextFieldProps & { copyDisabled?: boolean }) {
  const inputSlotProps =
    typeof slotProps?.input === "object" && slotProps.input !== null ? slotProps.input : undefined;

  return (
    <TextField
      value={value}
      slotProps={{
        ...slotProps,
        input: {
          ...inputSlotProps,
          endAdornment: (
            <InputAdornment position="end">
              <IconButton
                title="Copy"
                disabled={copyDisabled || !value}
                onClick={() => navigator.clipboard.writeText(`${value}`)}
              >
                <ContentCopyIcon fontSize="small" />
              </IconButton>
            </InputAdornment>
          ),
        },
      }}
      {...restProps}
    />
  );
}
