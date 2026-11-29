import { Card, CompactSelect, Details, Field, Grid, GridItem, Stack } from "@loomarr/design-system";
import type { DiagnosticsSearch } from "../../diagnostics-page";
import type { ProcessFiltersProps } from "./process-filters.type";

const ProcessFilters = ({ filters, onChange }: ProcessFiltersProps) => (
  <Card padding={12}>
    <Grid columns={{ base: 1, sm: 2 }} gap="3">
      <CompactSelect<DiagnosticsSearch["processRange"]>
        label="Process time range"
        onValueChange={(processRange) => onChange({ ...filters, processRange })}
        options={[
          { value: "1h", label: "Last hour" },
          { value: "6h", label: "Last 6 hours" },
          { value: "24h", label: "Last 24 hours" },
        ]}
        value={filters.processRange}
      />
      <CompactSelect<DiagnosticsSearch["processStatus"]>
        label="Process status"
        onValueChange={(processStatus) => onChange({ ...filters, processStatus })}
        options={[
          { value: "all", label: "All statuses" },
          { value: "running", label: "Running" },
          { value: "succeeded", label: "Succeeded" },
          { value: "failed", label: "Failed" },
          { value: "cancelled", label: "Cancelled" },
          { value: "interrupted", label: "Interrupted" },
        ]}
        value={filters.processStatus}
      />
      <GridItem span={{ base: 1, sm: "full" }}>
        <Details summary="More filters" tone="secondary">
          <Stack paddingTop={8}>
            <Grid columns={{ base: 1, sm: 3 }} gap="3">
              <Field
                accessibilityLabel="Process purpose"
                autoCapitalize="none"
                autoCorrect={false}
                onChangeText={(processPurpose) => onChange({ ...filters, processPurpose })}
                placeholder="Purpose"
                value={filters.processPurpose}
              />
              <Field
                accessibilityLabel="Process Channel id"
                autoCapitalize="none"
                autoCorrect={false}
                onChangeText={(processChannelId) => onChange({ ...filters, processChannelId })}
                placeholder="Channel id"
                value={filters.processChannelId}
              />
              <Field
                accessibilityLabel="Process Job id"
                autoCapitalize="none"
                autoCorrect={false}
                onChangeText={(processJobId) => onChange({ ...filters, processJobId })}
                placeholder="Job id"
                value={filters.processJobId}
              />
            </Grid>
          </Stack>
        </Details>
      </GridItem>
    </Grid>
  </Card>
);

export { ProcessFilters };
