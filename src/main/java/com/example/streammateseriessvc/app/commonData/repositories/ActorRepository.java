package com.example.streammateseriessvc.app.commonData.repositories;

import com.example.streammateseriessvc.app.commonData.models.entities.Actor;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;
import org.springframework.stereotype.Repository;

import java.util.List;
import java.util.Optional;
import java.util.UUID;

@Repository
public interface ActorRepository extends JpaRepository<Actor, UUID> {
    Optional<Actor> findByNameInRealLifeAndImageURL(String nameInRealLife, String imageURL);

    // Ranks prefix matches ("syd..." -> "Sydney Sweeney") ahead of matches
    // buried mid-name, then breaks ties by TMDB popularity (descending) so a
    // well-known actor surfaces before an obscure same-prefix namesake.
    // popularity is stored as free-text (mirrors TMDB's own field) so the
    // regex guard avoids a cast error on any blank/legacy non-numeric value.
    @Query(value = "SELECT * FROM actors " +
            "WHERE LOWER(name_in_real_life) LIKE LOWER(CONCAT('%', :query, '%')) " +
            "ORDER BY " +
            "  CASE WHEN LOWER(name_in_real_life) LIKE LOWER(CONCAT(:query, '%')) THEN 0 ELSE 1 END, " +
            "  CASE WHEN popularity ~ '^[0-9]+(\\.[0-9]+)?$' THEN CAST(popularity AS DOUBLE PRECISION) ELSE 0 END DESC, " +
            "  name_in_real_life " +
            "LIMIT :limit", nativeQuery = true)
    List<Actor> suggestActors(@Param("query") String query, @Param("limit") int limit);
}
