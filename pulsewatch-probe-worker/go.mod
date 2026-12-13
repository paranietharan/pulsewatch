module pulsewatch-probe-worker

go 1.27.0

require (
	github.com/joho/godotenv v1.5.1
	github.com/rabbitmq/amqp091-go v1.16.0
	pulsewatch-contracts v0.0.0
)

require github.com/google/uuid v1.6.0 // indirect

replace pulsewatch-contracts => ../pkg/contracts
