// darkredis "github.com/Bobsans/DarkWS/go/v5/redis"
// redis     "github.com/redis/go-redis/v9"
rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", MaxRetries: -1})
defer rdb.Close()
s := server.New(nil)
defer s.Close()

bus, err := darkredis.New(rdb, "my-app:production", nil)
if err != nil {
    return err
}
if err := s.UseBackplane(ctx, bus); err != nil {
    return err
}
// Register actions and serve s as the /ws handler here.
