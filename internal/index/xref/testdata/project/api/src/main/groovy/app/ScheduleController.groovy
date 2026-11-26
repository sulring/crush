package app

import org.springframework.web.bind.annotation.*

@RestController
@RequestMapping(Routes.SCHEDULES)
class ScheduleController {

    private final ScheduleService service

    /** Returns one schedule. */
    @GetMapping('/{id}')
    ScheduleDto get(@PathVariable Long id) {
        service.find(id)
    }

    @PostMapping
    ResponseEntity<ScheduleDto> create(@RequestBody @Valid ScheduleDto dto) {
        ResponseEntity.ok(service.save(dto))
    }

    @RequestMapping(value = ['/{id}/publish', '/{id}/push'], method = RequestMethod.PUT)
    void publish(@PathVariable Long id) {
        service.publish(id)
    }
}
