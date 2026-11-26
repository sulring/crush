package app

class ScheduleDto {
    Long id
    String title
    Instant startsAt
    List<SlotDto> slots
}
