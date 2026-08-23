package com.example.streammateseriessvc.app.feather.dtos;

import lombok.AllArgsConstructor;
import lombok.Data;
import lombok.NoArgsConstructor;

@Data
@AllArgsConstructor
@NoArgsConstructor
public class CheckForNewEpRequest {
    private String id;
    private String title;
}
