package app

import org.springframework.amqp.rabbit.core.RabbitTemplate

@Component
class PlayoutPublisher {
    private final RabbitTemplate rabbitTemplate

    @Value('${playout.exchange}')
    String exchange

    @Value('${playout.routing.schedule}')
    String routingKey

    void scheduleChanged(ScheduleDto dto) {
        ScheduleUpdated event = new ScheduleUpdated(id: dto.id, startsAt: dto.startsAt)
        rabbitTemplate.convertAndSend(exchange, routingKey, event)
    }

    void ping() {
        rabbitTemplate.convertAndSend('', 'playout.ping', new Ping())
    }
}
