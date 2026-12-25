// Checks the offsets in app/recorder.go against the plugin's own header.
#include <cstddef>
#include "scs-telemetry-common.hpp"
#define AT(member, at) static_assert(offsetof(scsTelemetryMap_t, member) == at, #member)
AT(sdkActive, 0); AT(paused, 4); AT(scs_values.game, 52); AT(common_ui.time_abs, 64); AT(truck_f.fuel, 1000); AT(truck_f.truckOdometer, 1056); AT(config_s.truckBrand, 2364); AT(config_s.truckName, 2492);
static_assert(offsetof(eventLogBlock_t, lastSeq) == 8 && offsetof(eventLogBlock_t, sessionUtcMs) == 16 && offsetof(eventLogBlock_t, entries) == 32, "event header");
static_assert(sizeof(scsEventEntry_t) == 72 + 24 * 112 && offsetof(scsEventEntry_t, utcMs) == 8 && offsetof(scsEventEntry_t, gameTime) == 16 && offsetof(scsEventEntry_t, kind) == 40, "event");
static_assert(EVENT_LOG_VERSION == 2 && EVENT_LOG_CAPACITY == 512, "event log version");
int main() {}
